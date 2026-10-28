/* SPDX-License-Identifier: GPL-2.0-or-later OR BSD-3-Clause */
/* Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. */
#define _DEFAULT_SOURCE
#include "rshim_dma_vfio.h"
#include <assert.h>
#include <errno.h>
#include <pthread.h>
#include <stdbool.h>
#include <stdio.h>
#include <stdlib.h>
#include <time.h>
#include <unistd.h>

typedef struct { int index; } rshim_backend_t;
typedef struct {
  rshim_backend_t bd;
  struct rshim_dma_vfio dma;
  pthread_mutex_t dma_mutex;
  volatile uint8_t *rshim_regs;
  uint32_t bar_size;
  int device_fd, group_fd, container_fd;
} rshim_pcie_t;
#define container_of(ptr,type,member) ((type *)((char *)(ptr) - offsetof(type, member)))
#define RSHIM_WARN(...) ((void)0)
#define RSHIM_ERR(...) ((void)0)
struct gate {
  pthread_mutex_t lock;
  pthread_cond_t changed;
  int inside, release, teardown_started, teardown_done, read_completed, closes;
  uint64_t completed;
  rshim_pcie_t *dev;
};
static struct gate gate;
static int rshim_pcie_enable_irq(rshim_pcie_t *dev, bool enable)
{ (void)dev; (void)enable; return 0; }
static int mock_close(int fd)
{ assert(fd >= 20); gate.closes++; return 0; }
static int mock_munmap(void *ptr, size_t size)
{ (void)ptr; (void)size; abort(); }

int rshim_dma_vfio_unmap(struct rshim_dma_vfio *dma)
{
  pthread_mutex_lock(&gate.lock);
  /* This would fail if DROP_MODE/timer teardown bypassed the new DMA mutex. */
  assert(gate.read_completed && dma->allocation);
  pthread_mutex_unlock(&gate.lock);
  dma->transport.enabled = 0;
  dma->mapped = 0;
  return 0;
}
void rshim_dma_vfio_free(struct rshim_dma_vfio *dma)
{
  assert(!dma->mapped && gate.closes == 3);
  free(dma->allocation);
  dma->allocation = NULL;
  dma->transport.buffer = NULL;
}
#define close mock_close
#define munmap mock_munmap
/* UPSTREAM_FUNCTIONS */
#undef close
#undef munmap

static int read_reg(void *ctx, uint32_t reg, uint64_t *value)
{
  struct gate *g = ctx;
  pthread_mutex_lock(&g->lock);
  if (reg == RSHIM_DMA_SESSION) {
    g->inside = 1;
    pthread_cond_broadcast(&g->changed);
    while (!g->release)
      pthread_cond_wait(&g->changed, &g->lock);
    *value = 42;
  } else if (reg == RSHIM_DMA_COMPLETED) {
    *value = g->completed;
    if (g->completed)
      g->read_completed = 1;
  } else {
    assert(reg == RSHIM_DMA_STATUS);
    *value = 1;
  }
  pthread_mutex_unlock(&g->lock);
  return 0;
}
static int write_reg(void *ctx, uint32_t reg, uint64_t value)
{
  struct gate *g = ctx;
  if (reg == RSHIM_DMA_DOORBELL) {
    assert(g->dev->dma.transport.buffer[0] == 0x5a);
    g->completed = value;
  }
  return 0;
}
static void *writer(void *ctx)
{
  rshim_pcie_t *dev = ctx;
  char bytes[8] = {0x5a};
  assert(rshim_pcie_boot_write(&dev->bd, bytes, sizeof(bytes)) == sizeof(bytes));
  return NULL;
}
static void *teardown(void *ctx)
{
  pthread_mutex_lock(&gate.lock);
  gate.teardown_started = 1;
  pthread_cond_broadcast(&gate.changed);
  pthread_mutex_unlock(&gate.lock);
  rshim_pcie_mmap_release(ctx);
  pthread_mutex_lock(&gate.lock);
  gate.teardown_done = 1;
  pthread_cond_broadcast(&gate.changed);
  pthread_mutex_unlock(&gate.lock);
  return NULL;
}
int main(void)
{
  rshim_pcie_t dev = {0};
  pthread_t writing, releasing;
  struct timespec deadline;
  int rc = 0;
  pthread_mutex_init(&dev.dma_mutex, NULL);
  pthread_mutex_init(&gate.lock, NULL);
  pthread_cond_init(&gate.changed, NULL);
  gate.dev = &dev;
  dev.device_fd = 20; dev.group_fd = 21; dev.container_fd = 30;
  dev.dma.allocation = calloc(1, 16384);
  assert(dev.dma.allocation);
  dev.dma.transport.buffer = dev.dma.allocation;
  dev.dma.transport.capacity = 16384;
  dev.dma.transport.iova = 0x10000;
  dev.dma.transport.enabled = 1;
  dev.dma.transport.ops.read = read_reg;
  dev.dma.transport.ops.write = write_reg;
  dev.dma.transport.ctx = &gate;
  dev.dma.mapped = 1;
  assert(!pthread_create(&writing, NULL, writer, &dev));
  pthread_mutex_lock(&gate.lock);
  while (!gate.inside) pthread_cond_wait(&gate.changed, &gate.lock);
  pthread_mutex_unlock(&gate.lock);
  assert(!pthread_create(&releasing, NULL, teardown, &dev));
  pthread_mutex_lock(&gate.lock);
  while (!gate.teardown_started) pthread_cond_wait(&gate.changed, &gate.lock);
  clock_gettime(CLOCK_REALTIME, &deadline);
  deadline.tv_nsec += 100000000;
  if (deadline.tv_nsec >= 1000000000) { deadline.tv_sec++; deadline.tv_nsec -= 1000000000; }
  while (!gate.teardown_done && rc == 0)
    rc = pthread_cond_timedwait(&gate.changed, &gate.lock, &deadline);
  assert(rc == ETIMEDOUT && !gate.teardown_done && dev.dma.allocation);
  gate.release = 1;
  pthread_cond_broadcast(&gate.changed);
  pthread_mutex_unlock(&gate.lock);
  assert(!pthread_join(writing, NULL));
  assert(!pthread_join(releasing, NULL));
  assert(gate.teardown_done && !dev.dma.allocation);
  pthread_mutex_destroy(&dev.dma_mutex);
  pthread_cond_destroy(&gate.changed);
  pthread_mutex_destroy(&gate.lock);
  puts("Actual PCI DMA teardown serialization test passed");
  return 0;
}
