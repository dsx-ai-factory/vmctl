/* SPDX-License-Identifier: GPL-2.0-or-later OR BSD-3-Clause */
/* Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. */
#define _DEFAULT_SOURCE
#include <assert.h>
#include <errno.h>
#include <linux/vfio.h>
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <unistd.h>
#include "rshim_dma_vfio.h"

static uint8_t config_space[256];
static int coherent, map_error, unmap_error, partial_unmap, bad_info;
static int maps, unmaps, live_mapping, closed_container, allocation_freed;
static void *mapped_buffer;
static uint64_t mapped_iova, mapped_size;
static int mock_ioctl(int fd, unsigned long request, ...);
static ssize_t mock_pread(int fd, void *buf, size_t size, off_t offset);
static void tracked_free(void *ptr);
#define ioctl mock_ioctl
#define pread mock_pread
#define free tracked_free
#include "rshim_dma_vfio.c"
#undef ioctl
#undef pread
#undef free

static void tracked_free(void *ptr)
{
  if (ptr && ptr == mapped_buffer) {
    assert(!live_mapping || closed_container);
    allocation_freed++;
    mapped_buffer = NULL;
  }
  free(ptr);
}

static ssize_t mock_pread(int fd, void *buf, size_t size, off_t offset)
{
  assert(fd == 20 && size == 256);
  assert((uint64_t)offset == (uint64_t)VFIO_PCI_CONFIG_REGION_INDEX << 40);
  memcpy(buf, config_space, size);
  return size;
}

static int mock_ioctl(int fd, unsigned long request, ...)
{
  va_list args;
  assert(fd == 30);
  va_start(args, request);
  if (request == VFIO_CHECK_EXTENSION) {
    assert(va_arg(args, int) == VFIO_DMA_CC_IOMMU);
    va_end(args);
    return coherent;
  }
  void *ptr = va_arg(args, void *);
  va_end(args);
  if (request == VFIO_IOMMU_GET_INFO) {
    struct vfio_iommu_type1_info *info = ptr;
    size_t total = sizeof(*info) +
      sizeof(struct vfio_iommu_type1_info_cap_iova_range) +
      2 * sizeof(struct vfio_iova_range);
    uint32_t supplied = info->argsz;
    info->argsz = total;
    info->flags = VFIO_IOMMU_INFO_PGSIZES | VFIO_IOMMU_INFO_CAPS;
    info->iova_pgsizes = 4096;
    info->cap_offset = 0;
    if (supplied < total)
      return 0;
    struct vfio_iommu_type1_info_cap_iova_range *range =
      (void *)((uint8_t *)info + sizeof(*info));
    info->cap_offset = sizeof(*info);
    range->header.id = VFIO_IOMMU_TYPE1_INFO_CAP_IOVA_RANGE;
    range->header.version = 1;
    range->nr_iovas = 2;
    range->iova_ranges[0].start = 0x1000;
    range->iova_ranges[0].end = 0x1fff; /* too small */
    range->iova_ranges[1].start = 0x12345;
    range->iova_ranges[1].end = 0x1ffff;
    if (bad_info == 1)
      info->flags &= ~VFIO_IOMMU_INFO_CAPS;
    if (bad_info == 2)
      range->nr_iovas = UINT32_MAX;
    if (bad_info == 3) {
      range->header.id = 99;
      range->header.next = info->cap_offset;
    }
    if (bad_info == 4)
      range->iova_ranges[1].end = 0x13000;
    if (bad_info == 5)
      info->argsz = total + 8;
    return 0;
  }
  if (request == VFIO_IOMMU_MAP_DMA) {
    struct vfio_iommu_type1_dma_map *map = ptr;
    maps++;
    assert(map->flags == VFIO_DMA_MAP_FLAG_READ);
    assert(!(map->vaddr & 4095) && !(map->iova & 4095));
    assert(map->iova >= 0x12345 && map->iova + map->size <= 0x20000);
    if (map_error) { errno = EACCES; return -1; }
    mapped_buffer = (void *)(uintptr_t)map->vaddr;
    mapped_iova = map->iova; mapped_size = map->size;
    live_mapping = 1;
    return 0;
  }
  if (request == VFIO_IOMMU_UNMAP_DMA) {
    struct vfio_iommu_type1_dma_unmap *unmap = ptr;
    unmaps++;
    assert(live_mapping && !allocation_freed);
    assert(unmap->iova == mapped_iova && unmap->size == mapped_size);
    if (unmap_error) { errno = EIO; return -1; }
    if (partial_unmap) { unmap->size /= 2; return 0; }
    live_mapping = 0;
    return 0;
  }
  abort();
}

static void put32(uint8_t *p, uint32_t v)
{
  p[0] = v; p[1] = v >> 8; p[2] = v >> 16; p[3] = v >> 24;
}

static void reset(struct rshim_dma_vfio *dma, uint8_t *bar)
{
  memset(dma, 0, sizeof(*dma));
  memset(config_space, 0, sizeof(config_space));
  config_space[6] = 0x10; config_space[0x34] = 0x40;
  config_space[0x40] = 9; config_space[0x42] = 32; config_space[0x43] = 1;
  put32(config_space + 0x44, 0x4d485352);
  put32(config_space + 0x4c, RSHIM_DMA_BASE);
  put32(config_space + 0x50, RSHIM_DMA_SPAN);
  put32(config_space + 0x54, RSHIM_DMA_LIMIT);
  put32(config_space + 0x58, 1);
  *(uint64_t *)(bar + RSHIM_DMA_BASE + RSHIM_DMA_MAX_CHUNK) = htole64(RSHIM_DMA_LIMIT);
  coherent = 1; map_error = 0; unmap_error = 0; partial_unmap = 0; bad_info = 0;
  maps = 0; unmaps = 0; live_mapping = 0; closed_container = 0;
  allocation_freed = 0; mapped_buffer = NULL;
}

int main(void)
{
  struct rshim_dma_vfio dma;
  uint8_t *bar = calloc(1, 0x800000);
  assert(bar);
  reset(&dma, bar);
  assert(!rshim_dma_vfio_setup(&dma, 20, 30, bar, 0x800000, 16384));
  assert(dma.transport.enabled && dma.transport.capacity == 16384);
  assert(!strcmp(dma.setup_stage, "ready"));
  assert(dma.transport.iova == 0x13000 && maps == 1 && live_mapping);
  assert(!rshim_dma_vfio_unmap(&dma));
  assert(!dma.transport.enabled && !live_mapping && unmaps == 1 && !allocation_freed);
  rshim_dma_vfio_free(&dma);
  assert(allocation_freed == 1);

  for (int scenario = 0; scenario < 2; scenario++) {
    reset(&dma, bar);
    assert(!rshim_dma_vfio_setup(&dma, 20, 30, bar, 0x800000, 16384));
    unmap_error = scenario == 0; partial_unmap = scenario == 1;
    assert(rshim_dma_vfio_unmap(&dma) == -EIO);
    assert(dma.mapped && !allocation_freed && !dma.transport.enabled);
    closed_container = 1; /* owner closes VFIO before releasing failed-unmap RAM */
    rshim_dma_vfio_free(&dma);
    assert(allocation_freed == 1);
  }
  reset(&dma, bar); config_space[0x43] = 2;
  assert(!rshim_dma_vfio_setup(&dma, 20, 30, bar, 0x800000, 16384));
  assert(!dma.transport.enabled && maps == 0);
  assert(!strcmp(dma.setup_stage, "capability"));
  reset(&dma, bar); coherent = 0;
  /* NoSnoop enforcement is not needed by the exact coherent CPU-copy ABI. */
  assert(!rshim_dma_vfio_setup(&dma, 20, 30, bar, 0x800000, 16384));
  assert(dma.transport.enabled && maps == 1 && live_mapping);
  assert(!strcmp(dma.setup_stage, "ready"));
  assert(!rshim_dma_vfio_unmap(&dma));
  rshim_dma_vfio_free(&dma);
  assert(allocation_freed == 1);
  for (int flags = 0; flags <= 3; flags++) {
    if (flags == 1) continue;
    reset(&dma, bar); coherent = 0;
    put32(config_space + 0x58, flags);
    assert(!rshim_dma_vfio_setup(&dma, 20, 30, bar, 0x800000, 16384));
    assert(!dma.transport.enabled && maps == 0);
    assert(!strcmp(dma.setup_stage, "capability"));
  }
  for (int scenario = 1; scenario <= 5; scenario++) {
    reset(&dma, bar); bad_info = scenario;
    assert(rshim_dma_vfio_setup(&dma, 20, 30, bar, 0x800000, 16384) < 0);
    assert(!dma.transport.enabled && maps == 0 && !dma.allocation);
    assert(!strcmp(dma.setup_stage, "iommu-ranges"));
  }
  reset(&dma, bar); map_error = 1;
  assert(rshim_dma_vfio_setup(&dma, 20, 30, bar, 0x800000, 16384) == -EACCES);
  assert(!strcmp(dma.setup_stage, "dma-map"));
  assert(!dma.transport.enabled && !dma.allocation && maps == 1);
  reset(&dma, bar);
  *(uint64_t *)(bar + RSHIM_DMA_BASE + RSHIM_DMA_MAX_CHUNK) = htole64(4096);
  assert(rshim_dma_vfio_setup(&dma, 20, 30, bar, 0x800000, 16384) == -EPROTO);
  assert(!strcmp(dma.setup_stage, "register-readback"));
  assert(!dma.transport.enabled && live_mapping && !allocation_freed);
  assert(!rshim_dma_vfio_unmap(&dma));
  rshim_dma_vfio_free(&dma);
  assert(allocation_freed == 1);
  free(bar);
  puts("RShim DMA VFIO mapping/lifetime tests passed");
  return 0;
}
