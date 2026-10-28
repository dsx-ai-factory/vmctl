/* SPDX-License-Identifier: GPL-2.0-or-later OR BSD-3-Clause */
/* Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. */
#include "rshim_dma.h"
#include <errno.h>
#include <string.h>

static uint32_t le32(const uint8_t *p)
{
  return (uint32_t)p[0] | ((uint32_t)p[1] << 8) |
         ((uint32_t)p[2] << 16) | ((uint32_t)p[3] << 24);
}

int rshim_dma_capability(const uint8_t config[256], uint64_t bar_size,
                         struct rshim_dma_cap *cap)
{
  uint8_t seen[256] = {0};
  unsigned int pos;

  if (!(config[6] & 0x10))
    return 0;
  pos = config[0x34];
  while (pos) {
    if (pos < 0x40 || pos > 0xfc || (pos & 3) || seen[pos])
      return 0;
    seen[pos] = 1;
    if (config[pos] == 0x09 && pos <= 256 - 32 &&
        config[pos + 2] == 32 && config[pos + 3] == 1 &&
        le32(config + pos + 4) == 0x4d485352 &&
        le32(config + pos + 8) == 0 &&
        le32(config + pos + 12) == RSHIM_DMA_BASE &&
        le32(config + pos + 16) == RSHIM_DMA_SPAN &&
        le32(config + pos + 20) >= 8 &&
        le32(config + pos + 20) <= RSHIM_DMA_LIMIT &&
        !(le32(config + pos + 20) & 7) &&
        le32(config + pos + 24) == 1 &&
        le32(config + pos + 28) == 0 &&
        bar_size >= RSHIM_DMA_BASE + RSHIM_DMA_SPAN) {
      cap->base = RSHIM_DMA_BASE;
      cap->max_chunk = le32(config + pos + 20);
      return 1;
    }
    pos = config[pos + 1];
  }
  return 0;
}

int rshim_dma_iova(uint64_t start, uint64_t end, uint64_t alignment,
                    uint64_t size, uint64_t *iova)
{
  uint64_t address;
  if (!alignment || (alignment & (alignment - 1)) || !size ||
      start > end || start > UINT64_MAX - (alignment - 1))
    return 0;
  address = (start + alignment - 1) & ~(alignment - 1);
  /* Avoid the null DMA address even when the IOMMU permits it. */
  if (!address)
    address = alignment;
  if (address > end || size - 1 > end - address)
    return 0;
  *iova = address;
  return 1;
}

void rshim_dma_begin(struct rshim_dma *dma)
{
  dma->mode = RSHIM_DMA_UNDECIDED;
  dma->session = 0;
  dma->sequence = 0;
  dma->pending = 0;
  dma->chunks = 0;
  dma->bytes = 0;
  dma->error = 0;
}

static ssize_t fail(struct rshim_dma *dma, int error)
{
  dma->mode = RSHIM_DMA_FAILED;
  dma->error = error;
  return error;
}

void rshim_dma_abort(struct rshim_dma *dma, int error)
{
  if (error < 0 && (dma->mode == RSHIM_DMA_ACTIVE ||
      (dma->mode == RSHIM_DMA_UNDECIDED && dma->enabled)))
    fail(dma, error);
}

ssize_t rshim_dma_write(struct rshim_dma *dma, const void *data, size_t size)
{
  uint64_t current, status, completed;
  int rc;

  if (dma->mode == RSHIM_DMA_FAILED)
    return dma->error;
  if (dma->mode == RSHIM_DMA_UNDECIDED) {
    if (!dma->enabled) {
      dma->mode = RSHIM_DMA_FIFO;
    } else {
      dma->mode = RSHIM_DMA_ACTIVE;
      rc = dma->ops.read(dma->ctx, RSHIM_DMA_SESSION, &dma->session);
      if (rc)
        return fail(dma, rc);
      rc = dma->ops.read(dma->ctx, RSHIM_DMA_COMPLETED, &completed);
      if (rc)
        return fail(dma, rc);
      if (!dma->session || completed == UINT64_MAX)
        return fail(dma, -EPROTO);
      dma->sequence = completed + 1;
    }
  }
  if (dma->mode == RSHIM_DMA_FIFO)
    return -EOPNOTSUPP;
  if (!dma->enabled)
    return fail(dma, -ENODEV);
  if (!size || (size & 7) || size > dma->capacity || !dma->sequence)
    return fail(dma, -EINVAL);
  rc = dma->ops.read(dma->ctx, RSHIM_DMA_SESSION, &current);
  if (rc)
    return fail(dma, rc);
  if (current != dma->session)
    return fail(dma, -ESTALE);

  if (dma->pending) {
    if (dma->pending != size || memcmp(data, dma->buffer, size))
      return fail(dma, -EINVAL);
  } else {
    memcpy(dma->buffer, data, size);
    dma->pending = size;
  }
  /* The backend supplies release ordering before the MMIO doorbell. */
  rc = dma->ops.write(dma->ctx, RSHIM_DMA_ADDRESS, dma->iova);
  if (!rc)
    rc = dma->ops.write(dma->ctx, RSHIM_DMA_LENGTH, size);
  if (!rc)
    rc = dma->ops.write(dma->ctx, RSHIM_DMA_EXPECTED_SESSION, dma->session);
  if (!rc)
    rc = dma->ops.write(dma->ctx, RSHIM_DMA_DOORBELL, dma->sequence);
  if (rc)
    return fail(dma, rc);
  /* Version 1 promises the doorbell synchronously finishes its memory read. */
  rc = dma->ops.read(dma->ctx, RSHIM_DMA_STATUS, &status);
  if (!rc)
    rc = dma->ops.read(dma->ctx, RSHIM_DMA_COMPLETED, &completed);
  if (rc)
    return fail(dma, rc);
  if (status == 2) {
    if (completed >= dma->sequence)
      return fail(dma, -EPROTO);
    return 0;
  }
  if (status != 1 || completed != dma->sequence) {
    switch (status) {
    case 3: return fail(dma, -EINVAL);
    case 4: return fail(dma, -EIO);
    case 5: return fail(dma, -ESTALE);
    case 6: return fail(dma, -ENODEV);
    default: return fail(dma, -EPROTO);
    }
  }
  dma->pending = 0;
  dma->chunks++;
  dma->bytes += size;
  dma->sequence++;
  return (ssize_t)size;
}
