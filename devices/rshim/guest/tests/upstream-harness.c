/* SPDX-License-Identifier: GPL-2.0-or-later OR BSD-3-Clause */
/* Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. */
/* test-upstream.py inserts the actual patched upstream boot functions below. */
#define _DEFAULT_SOURCE
#define main transport_test_main
#include "transport-test.c"
#undef main
#include <pthread.h>
#include <stdlib.h>
#include <time.h>
#include <unistd.h>

#define BOOT_BUF_SIZE 16384
#define MIN(a,b) ((a) < (b) ? (a) : (b))
#define RSH_DEV_TYPE_BOOT 1
#define RSHIM_CHANNEL 0
#define RSH_BOOT_CONTROL__BOOT_MODE_VAL_EMMC 1
#define RSHIM_REG_SIZE_8B 8
#define RSHIM_ERR(...) ((void)0)
#define RSHIM_INFO(...) ((void)0)
struct fake_regs { uint32_t boot_control, boot_fifo_data; };
typedef struct backend rshim_backend_t;
struct backend {
  pthread_mutex_t mutex;
  int index, is_in_boot_write, is_boot_open, boot_rem_cnt, boot_timeout;
  uint64_t boot_rem_data;
  time_t boot_write_time;
  char *boot_buf[2];
  struct fake_regs *regs;
  ssize_t (*write)(rshim_backend_t *, int, const char *, size_t);
  ssize_t (*boot_transport_write)(rshim_backend_t *, const char *, size_t);
  int (*boot_transport_defer_close)(rshim_backend_t *);
  void (*boot_transport_abort)(rshim_backend_t *, int);
  void (*boot_transport_end)(rshim_backend_t *, int);
  int (*write_rshim)(rshim_backend_t *, uint32_t, uint32_t, uint64_t, int);
  struct fake fake;
  int legacy_writes, close_called, close_error, forbid_close_before_tail;
  size_t expected_at_close;
};
static int wait_for_boot_done(rshim_backend_t *bd) { (void)bd; return 0; }
static void rshim_work_signal(rshim_backend_t *bd) { (void)bd; }
static void rshim_deref(rshim_backend_t *bd) { (void)bd; }

/* UPSTREAM_FUNCTIONS */

static ssize_t legacy(rshim_backend_t *bd, int type, const char *data, size_t n)
{
  assert(type == RSH_DEV_TYPE_BOOT);
  assert(bd->fake.used + n <= sizeof(bd->fake.output));
  memcpy(bd->fake.output + bd->fake.used, data, n);
  bd->fake.used += n; bd->legacy_writes++;
  return n;
}
static ssize_t bulk(rshim_backend_t *bd, const char *data, size_t n)
{
  return rshim_dma_write(&bd->fake.dma, data, n);
}
static int defer_close(rshim_backend_t *bd)
{
  struct rshim_dma *d = &bd->fake.dma;
  return d->mode != RSHIM_DMA_FIFO &&
    (d->enabled || d->mode == RSHIM_DMA_ACTIVE || d->mode == RSHIM_DMA_FAILED);
}
static void abort_stream(rshim_backend_t *bd, int error)
{
  rshim_dma_abort(&bd->fake.dma, error);
}
static void end_stream(rshim_backend_t *bd, int error)
{
  bd->close_called++;
  bd->close_error = bd->fake.dma.error ? bd->fake.dma.error : error;
  assert(!bd->fake.dma.pending || bd->close_error);
}
static int reg_write(rshim_backend_t *bd, uint32_t channel, uint32_t addr,
                       uint64_t value, int size)
{
  (void)channel;
  assert(size == 8);
  if (addr == bd->regs->boot_control) {
    assert(value == 1);
    if (bd->forbid_close_before_tail)
      assert(bd->fake.used == bd->expected_at_close);
    return 0;
  }
  assert(addr == bd->regs->boot_fifo_data);
  legacy(bd, RSH_DEV_TYPE_BOOT, (const char *)&value, 8);
  return 0;
}
static int copy_data(void *out, const void *in, int size)
{
  memcpy(out, in, size); return 0;
}
static int interrupted_after_busy(void *ctx)
{
  rshim_backend_t *bd = ctx;
  return bd->fake.doors > 0;
}
static void start(rshim_backend_t *bd, int dma)
{
  static struct fake_regs regs = {0, 8};
  memset(bd, 0, sizeof(*bd));
  assert(!pthread_mutex_init(&bd->mutex, NULL));
  init(&bd->fake); bd->fake.dma.enabled = dma;
  bd->regs = &regs; bd->boot_timeout = 5; time(&bd->boot_write_time);
  bd->boot_buf[0] = malloc(BOOT_BUF_SIZE); bd->boot_buf[1] = malloc(BOOT_BUF_SIZE);
  assert(bd->boot_buf[0] && bd->boot_buf[1]);
  bd->is_boot_open = 1; bd->write = legacy; bd->write_rshim = reg_write;
  bd->boot_transport_write = bulk; bd->boot_transport_defer_close = defer_close;
  bd->boot_transport_abort = abort_stream; bd->boot_transport_end = end_stream;
}
static void finish(rshim_backend_t *bd)
{
  free(bd->boot_buf[0]); free(bd->boot_buf[1]);
  assert(!pthread_mutex_destroy(&bd->mutex));
}
int main(void)
{
  rshim_backend_t bd;
  unsigned char data[BOOT_BUF_SIZE + 11];
  for (size_t i = 0; i < sizeof(data); i++) data[i] = i % 251;
  for (int dma = 0; dma <= 1; dma++) {
    start(&bd, dma);
    assert(rshim_boot_write(&bd, (char *)data, 3, copy_data, NULL, NULL) == 3);
    assert(rshim_boot_write(&bd, (char *)data + 3, sizeof(data) - 3,
                           copy_data, NULL, NULL) == sizeof(data) - 3);
    if (dma) {
      bd.fake.busy = 2;
      bd.forbid_close_before_tail = 1;
      bd.expected_at_close = (sizeof(data) + 7) & ~(size_t)7;
    }
    rshim_boot_release(&bd);
    assert(bd.fake.used == ((sizeof(data) + 7) & ~(size_t)7));
    assert(!memcmp(data, bd.fake.output, sizeof(data)));
    for (size_t i = sizeof(data); i < bd.fake.used; i++) assert(bd.fake.output[i] == 0);
    assert(dma ? bd.fake.dma.chunks > 0 && !bd.legacy_writes : bd.legacy_writes > 0);
    assert(bd.close_called == 1 && bd.close_error == 0);
    finish(&bd);
  }
  start(&bd, 1); bd.fake.busy = 100;
  assert(rshim_boot_write(&bd, (char *)data, 8, copy_data,
                          interrupted_after_busy, &bd) == -EINTR);
  assert(bd.fake.dma.error == -EINTR);
  rshim_boot_release(&bd);
  assert(bd.close_error == -EINTR && bd.legacy_writes == 0 && bd.fake.used == 0);
  finish(&bd);
  start(&bd, 1); bd.fake.busy = 100;
  bd.boot_write_time -= 10;
  assert(rshim_boot_write(&bd, (char *)data, 8, copy_data, NULL, NULL) == -ETIMEDOUT);
  rshim_boot_release(&bd);
  assert(bd.close_error == -ETIMEDOUT && bd.legacy_writes == 0);
  finish(&bd);
  puts("Actual upstream boot write/release regression tests passed");
  return 0;
}
