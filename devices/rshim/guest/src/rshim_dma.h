/* SPDX-License-Identifier: GPL-2.0-or-later OR BSD-3-Clause */
/* Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. */
#ifndef RSHIM_DMA_H
#define RSHIM_DMA_H

#include <stddef.h>
#include <stdint.h>
#include <sys/types.h>

#define RSHIM_DMA_BASE 0x700000U
#define RSHIM_DMA_SPAN 0x100U
#define RSHIM_DMA_LIMIT (1024U * 1024U)
#define RSHIM_DMA_ADDRESS 0x00U
#define RSHIM_DMA_LENGTH 0x08U
#define RSHIM_DMA_SESSION 0x10U
#define RSHIM_DMA_EXPECTED_SESSION 0x18U
#define RSHIM_DMA_DOORBELL 0x20U
#define RSHIM_DMA_COMPLETED 0x28U
#define RSHIM_DMA_STATUS 0x30U
#define RSHIM_DMA_MAX_CHUNK 0x38U

struct rshim_dma_cap {
  uint32_t base;
  uint32_t max_chunk;
};

struct rshim_dma_ops {
  int (*read)(void *ctx, uint32_t reg, uint64_t *value);
  int (*write)(void *ctx, uint32_t reg, uint64_t value);
};

enum rshim_dma_mode {
  RSHIM_DMA_UNDECIDED, RSHIM_DMA_FIFO, RSHIM_DMA_ACTIVE, RSHIM_DMA_FAILED
};

struct rshim_dma {
  struct rshim_dma_ops ops;
  void *ctx;
  uint8_t *buffer;
  size_t capacity;
  uint64_t iova;
  uint64_t session;
  uint64_t sequence;
  uint64_t chunks;
  uint64_t bytes;
  size_t pending;
  enum rshim_dma_mode mode;
  int error;
  int enabled;
};

/* A predicate: unrecognized/malformed capabilities must leave stock PCI alone. */
int rshim_dma_capability(const uint8_t config[256], uint64_t bar_size,
                         struct rshim_dma_cap *cap);
/* Find an aligned inclusive range without overflowing; zero means no fit. */
int rshim_dma_iova(uint64_t start, uint64_t end, uint64_t alignment,
                    uint64_t size, uint64_t *iova);
void rshim_dma_begin(struct rshim_dma *dma);
void rshim_dma_abort(struct rshim_dma *dma, int error);
/* -EOPNOTSUPP is returned only for a stream selected for legacy FIFO. */
ssize_t rshim_dma_write(struct rshim_dma *dma, const void *data, size_t size);

#endif
