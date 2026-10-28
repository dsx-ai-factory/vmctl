/* SPDX-License-Identifier: GPL-2.0-or-later OR BSD-3-Clause */
/* Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. */
#ifdef __linux__
#include "rshim_dma_vfio.h"
#include <endian.h>
#include <errno.h>
#include <linux/vfio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <unistd.h>

static int dma_read(void *ctx, uint32_t reg, uint64_t *value)
{
  struct rshim_dma_vfio *dma = ctx;
  if (!dma->bar || !dma->transport.enabled)
    return -ENODEV;
  *value = le64toh(*(volatile uint64_t *)(dma->bar + dma->base + reg));
  __sync_synchronize();
  return 0;
}

static int dma_write(void *ctx, uint32_t reg, uint64_t value)
{
  struct rshim_dma_vfio *dma = ctx;
  if (!dma->bar || !dma->transport.enabled)
    return -ENODEV;
  __sync_synchronize();
  *(volatile uint64_t *)(dma->bar + dma->base + reg) = htole64(value);
  return 0;
}

static int dma_mapping(int fd, size_t capacity, uint64_t *iova,
                         size_t *alignment, size_t *map_size)
{
  struct vfio_iommu_type1_info initial = {.argsz = sizeof(initial)};
  struct vfio_iommu_type1_info *info;
  uint64_t page, system_page;
  uint32_t offset, limit, visited = 0;
  int rc = -ENOTSUP;
  long value = sysconf(_SC_PAGESIZE);

  if (value <= 0)
    return -EINVAL;
  system_page = (uint64_t)value;
  if (ioctl(fd, VFIO_IOMMU_GET_INFO, &initial) < 0)
    return -errno;
  if (initial.argsz < sizeof(initial) || initial.argsz > 65536)
    return -EPROTO;
  limit = initial.argsz;
  info = calloc(1, limit);
  if (!info)
    return -ENOMEM;
  info->argsz = limit;
  if (ioctl(fd, VFIO_IOMMU_GET_INFO, info) < 0) {
    rc = -errno;
    goto done;
  }
  if (info->argsz > limit || info->argsz < sizeof(*info)) {
    rc = -EPROTO;
    goto done;
  }
  limit = info->argsz;
  if (!(info->flags & VFIO_IOMMU_INFO_PGSIZES) ||
      !(info->flags & VFIO_IOMMU_INFO_CAPS) || !info->iova_pgsizes)
    goto done;
  page = info->iova_pgsizes & (~info->iova_pgsizes + 1);
  if (page < system_page)
    page = system_page;
  if ((page & (page - 1)) || page > SIZE_MAX ||
      capacity > SIZE_MAX - (page - 1)) {
    rc = -EOVERFLOW;
    goto done;
  }
  *alignment = (size_t)page;
  *map_size = (capacity + page - 1) & ~(page - 1);
  offset = info->cap_offset;
  while (offset) {
    struct vfio_info_cap_header *header;
    struct vfio_iommu_type1_info_cap_iova_range *ranges;
    uint32_t i;
    if (offset < sizeof(*info) || (offset & 7) ||
        offset > limit - sizeof(*header) || ++visited > limit / 8) {
      rc = -EPROTO;
      goto done;
    }
    header = (void *)((uint8_t *)info + offset);
    if (header->id == VFIO_IOMMU_TYPE1_INFO_CAP_IOVA_RANGE) {
      if (header->version != 1 || limit - offset < sizeof(*ranges)) {
        rc = -EPROTO;
        goto done;
      }
      ranges = (void *)header;
      if (ranges->nr_iovas > (limit - offset - sizeof(*ranges)) /
                              sizeof(ranges->iova_ranges[0])) {
        rc = -EPROTO;
        goto done;
      }
      for (i = 0; i < ranges->nr_iovas; i++) {
        if (rshim_dma_iova(ranges->iova_ranges[i].start,
                            ranges->iova_ranges[i].end, page, *map_size, iova)) {
          rc = 0;
          goto done;
        }
      }
      rc = -ENOSPC;
      goto done;
    }
    offset = header->next;
  }
done:
  free(info);
  return rc;
}

int rshim_dma_vfio_setup(struct rshim_dma_vfio *dma, int device_fd,
                         int container_fd, volatile uint8_t *bar,
                         uint64_t bar_size, size_t capacity)
{
  struct rshim_dma_cap cap;
  struct vfio_iommu_type1_dma_map map = {.argsz = sizeof(map)};
  uint8_t config[256];
  size_t alignment;
  uint64_t max_chunk;
  int rc;
  ssize_t bytes;

  /* Setup happens before any boot transfer; no capability means stock FIFO. */
  dma->setup_stage = "pci-config-read";
  bytes = pread(device_fd, config, sizeof(config),
                (uint64_t)VFIO_PCI_CONFIG_REGION_INDEX << 40);
  if (bytes < 0)
    return -errno;
  if (bytes != sizeof(config))
    return -EIO;
  dma->setup_stage = "capability";
  if (!rshim_dma_capability(config, bar_size, &cap))
    return 0;
  /* The exact RSHM v1 capability guarantees synchronous, coherent CPU-memory
   * copying by the virtual device. VFIO_DMA_CC_IOMMU instead asks whether the
   * IOMMU can enforce coherence against devices issuing PCIe NoSnoop requests;
   * this transport cannot issue those requests. It is not a prerequisite for
   * this capability. VFIO still owns pinning and IOVA mapping below. */
  if (capacity > cap.max_chunk)
    capacity = cap.max_chunk;
  dma->setup_stage = "iommu-ranges";
  rc = dma_mapping(container_fd, capacity, &dma->transport.iova,
                     &alignment, &dma->map_size);
  if (rc)
    return rc;
  dma->setup_stage = "buffer-allocation";
  rc = posix_memalign(&dma->allocation, alignment, dma->map_size);
  if (rc)
    return -rc;
  memset(dma->allocation, 0, dma->map_size);
  map.vaddr = (uintptr_t)dma->allocation;
  map.iova = dma->transport.iova;
  map.size = dma->map_size;
  map.flags = VFIO_DMA_MAP_FLAG_READ;
  dma->setup_stage = "dma-map";
  if (ioctl(container_fd, VFIO_IOMMU_MAP_DMA, &map) < 0) {
    rc = -errno;
    free(dma->allocation);
    dma->allocation = NULL;
    return rc;
  }
  dma->mapped = 1;
  dma->container_fd = container_fd;
  dma->base = cap.base;
  dma->bar = bar;
  dma->transport.buffer = dma->allocation;
  dma->transport.capacity = capacity;
  dma->transport.ops.read = dma_read;
  dma->transport.ops.write = dma_write;
  dma->transport.ctx = dma;
  dma->transport.enabled = 1;
  dma->setup_stage = "register-readback";
  rc = dma_read(dma, RSHIM_DMA_MAX_CHUNK, &max_chunk);
  if (rc || max_chunk != cap.max_chunk) {
    dma->transport.enabled = 0;
    /* Retain the mapping until the normal VFIO teardown path unmaps it. */
    return rc ? rc : -EPROTO;
  }
  dma->setup_stage = "ready";
  return 0;
}

int rshim_dma_vfio_unmap(struct rshim_dma_vfio *dma)
{
  struct vfio_iommu_type1_dma_unmap unmap = {.argsz = sizeof(unmap)};
  dma->transport.enabled = 0;
  dma->bar = NULL;
  if (!dma->mapped)
    return 0;
  unmap.iova = dma->transport.iova;
  unmap.size = dma->map_size;
  if (ioctl(dma->container_fd, VFIO_IOMMU_UNMAP_DMA, &unmap) < 0)
    return -errno;
  if (unmap.size != dma->map_size)
    return -EIO;
  dma->mapped = 0;
  return 0;
}

void rshim_dma_vfio_free(struct rshim_dma_vfio *dma)
{
  free(dma->allocation);
  dma->allocation = NULL;
  dma->transport.buffer = NULL;
  dma->transport.enabled = 0;
  dma->mapped = 0;
}
#endif
