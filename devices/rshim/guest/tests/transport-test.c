/* SPDX-License-Identifier: GPL-2.0-or-later OR BSD-3-Clause */
/* Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. */
#include "rshim_dma.h"
#include <assert.h>
#include <errno.h>
#include <stdio.h>
#include <string.h>

struct fake {
  struct rshim_dma dma;
  unsigned char buffer[16384];
  unsigned char output[65536];
  uint64_t regs[8];
  size_t used;
  unsigned int doors;
  int busy;
  int reject;
  int io_error;
  int wrong_completed;
};

static int rd(void *ctx, uint32_t reg, uint64_t *value)
{
  struct fake *f = ctx;
  if (f->io_error)
    return -EIO;
  *value = f->regs[reg / 8];
  return 0;
}

static int wr(void *ctx, uint32_t reg, uint64_t value)
{
  struct fake *f = ctx;
  if (f->io_error)
    return -EIO;
  f->regs[reg / 8] = value;
  if (reg == RSHIM_DMA_DOORBELL) {
    size_t len = f->regs[RSHIM_DMA_LENGTH / 8];
    f->doors++;
    assert(f->dma.enabled && f->dma.buffer == f->buffer);
    assert(f->regs[RSHIM_DMA_ADDRESS / 8] == f->dma.iova);
    assert(f->regs[RSHIM_DMA_EXPECTED_SESSION / 8] ==
           f->regs[RSHIM_DMA_SESSION / 8]);
    if (f->busy) {
      f->busy--;
      f->regs[RSHIM_DMA_STATUS / 8] = 2;
    } else if (f->reject) {
      f->regs[RSHIM_DMA_STATUS / 8] = f->reject;
    } else {
      assert(f->used + len <= sizeof(f->output));
      memcpy(f->output + f->used, f->buffer, len);
      f->used += len;
      f->regs[RSHIM_DMA_STATUS / 8] = 1;
      if (!f->wrong_completed)
        f->regs[RSHIM_DMA_COMPLETED / 8] = value;
    }
  }
  return 0;
}

static void init(struct fake *f)
{
  memset(f, 0, sizeof(*f));
  f->dma.ops.read = rd;
  f->dma.ops.write = wr;
  f->dma.ctx = f;
  f->dma.buffer = f->buffer;
  f->dma.capacity = sizeof(f->buffer);
  f->dma.iova = 0x12340000;
  f->dma.enabled = 1;
  f->regs[RSHIM_DMA_SESSION / 8] = 42;
  rshim_dma_begin(&f->dma);
}

static void put32(unsigned char *p, uint32_t v)
{
  p[0] = v; p[1] = v >> 8; p[2] = v >> 16; p[3] = v >> 24;
}

static void capability(void)
{
  unsigned char c[256] = {0}, original[256];
  struct rshim_dma_cap cap;
  unsigned int i;
  c[6] = 0x10; c[0x34] = 0x40;
  c[0x40] = 9; c[0x42] = 32; c[0x43] = 1;
  put32(c + 0x44, 0x4d485352); put32(c + 0x4c, RSHIM_DMA_BASE);
  put32(c + 0x50, RSHIM_DMA_SPAN); put32(c + 0x54, RSHIM_DMA_LIMIT);
  put32(c + 0x58, 1);
  assert(rshim_dma_capability(c, 0x800000, &cap));
  assert(cap.max_chunk == RSHIM_DMA_LIMIT);
  assert(!rshim_dma_capability(c, RSHIM_DMA_BASE, &cap));
  memcpy(original, c, sizeof(c));
  /* Wrong version, length, BAR, magic, bounds, flags and reserved fields. */
  const unsigned int fields[] = {6, 0x40, 0x42, 0x43, 0x44, 0x48,
                                  0x4c, 0x50, 0x54, 0x58, 0x5c};
  for (i = 0; i < sizeof(fields) / sizeof(fields[0]); i++) {
    memcpy(c, original, sizeof(c));
    c[fields[i]] ^= 1;
    if (fields[i] == 6)
      c[6] = 0;
    assert(!rshim_dma_capability(c, 0x800000, &cap));
  }
  memset(c, 0, sizeof(c)); c[6] = 0x10; c[0x34] = 0x40;
  c[0x41] = 0x40; /* cycle */
  assert(!rshim_dma_capability(c, 0x800000, &cap));
  c[0x34] = 0xfc; c[0xfc] = 9;
  assert(!rshim_dma_capability(c, 0x800000, &cap));
  c[0x34] = 0x41;
  assert(!rshim_dma_capability(c, 0x800000, &cap));
}

static void iova_ranges(void)
{
  uint64_t iova;
  assert(rshim_dma_iova(0, 0xffff, 4096, 16384, &iova) && iova == 4096);
  assert(rshim_dma_iova(0x12345, 0x17fff, 4096, 16384, &iova) && iova == 0x13000);
  assert(!rshim_dma_iova(0x12345, 0x15fff, 4096, 16384, &iova));
  assert(!rshim_dma_iova(UINT64_MAX - 10, UINT64_MAX, 4096, 8, &iova));
  assert(!rshim_dma_iova(0x1000, UINT64_MAX, 3, 8, &iova));
  assert(!rshim_dma_iova(0x1000, 0xfff, 4096, 8, &iova));
  assert(!rshim_dma_iova(0, UINT64_MAX, 4096, UINT64_MAX, &iova));
}

static void transfer(void)
{
  struct fake f;
  unsigned char input[16384], tail[8] = {1, 2, 3, 0, 0, 0, 0, 0};
  memset(input, 0xa5, sizeof(input));
  init(&f);
  f.regs[RSHIM_DMA_COMPLETED / 8] = 8;
  f.busy = 2;
  assert(rshim_dma_write(&f.dma, input, sizeof(input)) == 0);
  assert(f.dma.sequence == 9 && f.dma.pending == sizeof(input));
  assert(rshim_dma_write(&f.dma, input, sizeof(input)) == 0);
  assert(f.used == 0 && f.dma.sequence == 9);
  assert(rshim_dma_write(&f.dma, input, sizeof(input)) == sizeof(input));
  assert(f.dma.sequence == 10 && f.dma.pending == 0);
  memset(input, 0xcc, sizeof(input)); /* accepted buffer can be reused */
  assert(rshim_dma_write(&f.dma, tail, sizeof(tail)) == sizeof(tail));
  assert(f.output[0] == 0xa5 && f.output[sizeof(input) - 1] == 0xa5);
  assert(!memcmp(f.output + sizeof(input), tail, sizeof(tail)));
  assert(f.dma.chunks == 2 && f.dma.bytes == sizeof(input) + sizeof(tail));
  assert(f.doors == 4);
}

static void fallback_and_errors(void)
{
  struct fake f;
  unsigned char data[16392] = {1};
  const int status[] = {0, 3, 4, 5, 6, 99};
  const int errors[] = {-EPROTO, -EINVAL, -EIO, -ESTALE, -ENODEV, -EPROTO};
  unsigned int i;
  init(&f); f.dma.enabled = 0;
  assert(rshim_dma_write(&f.dma, data, 8) == -EOPNOTSUPP);
  f.dma.enabled = 1;
  assert(rshim_dma_write(&f.dma, data, 8) == -EOPNOTSUPP);
  assert(f.doors == 0); /* never switch a FIFO stream mid-upload */
  rshim_dma_begin(&f.dma);
  assert(rshim_dma_write(&f.dma, data, 8) == 8);
  f.dma.enabled = 0;
  assert(rshim_dma_write(&f.dma, data, 8) == -ENODEV);
  f.dma.enabled = 1;
  assert(rshim_dma_write(&f.dma, data, 8) == -ENODEV);
  for (i = 0; i < sizeof(status) / sizeof(status[0]); i++) {
    init(&f); f.reject = status[i];
    if (status[i] == 0)
      f.wrong_completed = 1;
    assert(rshim_dma_write(&f.dma, data, 8) == errors[i]);
    f.reject = 0; f.wrong_completed = 0;
    assert(rshim_dma_write(&f.dma, data, 8) == errors[i]);
    assert(f.doors == 1); /* no retry/fallback after uncertain failure */
  }
  init(&f); f.busy = 1;
  assert(rshim_dma_write(&f.dma, data, 8) == 0);
  f.regs[RSHIM_DMA_SESSION / 8]++;
  assert(rshim_dma_write(&f.dma, data, 8) == -ESTALE && f.doors == 1);
  init(&f); f.busy = 1;
  assert(rshim_dma_write(&f.dma, data, 8) == 0);
  data[0]++;
  assert(rshim_dma_write(&f.dma, data, 8) == -EINVAL && f.doors == 1);
  init(&f); assert(rshim_dma_write(&f.dma, data, 7) == -EINVAL);
  init(&f); assert(rshim_dma_write(&f.dma, data, sizeof(data)) == -EINVAL);
  init(&f); assert(rshim_dma_write(&f.dma, data, 0) == -EINVAL);
  init(&f); f.io_error = 1;
  assert(rshim_dma_write(&f.dma, data, 8) == -EIO && f.doors == 0);
  init(&f); f.regs[RSHIM_DMA_COMPLETED / 8] = UINT64_MAX;
  assert(rshim_dma_write(&f.dma, data, 8) == -EPROTO && f.doors == 0);
}

int main(void)
{
  capability(); iova_ranges(); transfer(); fallback_and_errors();
  puts("RShim DMA transport tests passed");
  return 0;
}
