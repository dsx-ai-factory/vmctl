/* SPDX-License-Identifier: GPL-2.0-or-later OR BSD-3-Clause */
/* Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. */
#ifndef RSHIM_DMA_VFIO_H
#define RSHIM_DMA_VFIO_H
#include "rshim_dma.h"

struct rshim_dma_vfio {
  struct rshim_dma transport;
  volatile uint8_t *bar;
  uint32_t base;
  void *allocation;
  size_t map_size;
  int mapped;
  int container_fd;
  const char *setup_stage;
};

int rshim_dma_vfio_setup(struct rshim_dma_vfio *dma, int device_fd,
                         int container_fd, volatile uint8_t *bar,
                         uint64_t bar_size, size_t capacity);
int rshim_dma_vfio_unmap(struct rshim_dma_vfio *dma);
/* Call only after unmap succeeded OR the VFIO container/group/device closed. */
void rshim_dma_vfio_free(struct rshim_dma_vfio *dma);
#endif
