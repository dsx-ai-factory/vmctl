/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: MIT
 */

#include "qemu/osdep.h"
#include "qemu/module.h"
#undef type_init
#define type_init(function)
#include "../vmctl-pci.c"

struct QEMUBH {
    bool scheduled;
};

static struct {
    uint8_t received[64];
    unsigned used;
    bool transfer_active;
    bool reject_reply_address;
} requester;

Object *object_dynamic_cast_assert(Object *obj, const char *name,
                                  const char *file, int line, const char *func)
{
    return obj;
}

void i2c_bus_master(I2CBus *bus, QEMUBH *bh)
{
    I2CPendingMaster *node = g_new(I2CPendingMaster, 1);
    node->bh = bh;
    QSIMPLEQ_INSERT_TAIL(&bus->pending_masters, node, entry);
}

void i2c_schedule_pending_master(I2CBus *bus)
{
    I2CPendingMaster *node = QSIMPLEQ_FIRST(&bus->pending_masters);
    if (!node || bus->bh) {
        return;
    }
    bus->bh = node->bh;
    bus->bh->scheduled = true;
    QSIMPLEQ_REMOVE_HEAD(&bus->pending_masters, entry);
    g_free(node);
}

void i2c_bus_release(I2CBus *bus)
{
    bus->bh = NULL;
    i2c_schedule_pending_master(bus);
}

int i2c_start_send_async(I2CBus *bus, uint8_t dest)
{
    assert(bus->bh && !requester.transfer_active && dest == 0x20);
    if (requester.reject_reply_address) {
        requester.reject_reply_address = false;
        return 1;
    }
    requester.transfer_active = true;
    bus->bh->scheduled = true;
    return 0;
}

int i2c_send_async(I2CBus *bus, uint8_t byte)
{
    assert(requester.transfer_active && requester.used < sizeof(requester.received));
    requester.received[requester.used++] = byte;
    bus->bh->scheduled = true;
    return 0;
}

void i2c_end_transfer(I2CBus *bus)
{
    assert(bus->bh && requester.transfer_active);
    requester.transfer_active = false;
}

void qemu_bh_cancel(QEMUBH *bh)
{
    bh->scheduled = false;
}

static unsigned starts, stops, replies;
static uint8_t request;

static uint32_t transfer(uint64_t handle, uint32_t op, uint8_t value)
{
    (void)handle;
    switch (op) {
    case VMCTL_I2C_START_WRITE:
        starts++;
        request = 0;
        break;
    case VMCTL_I2C_READ:
        return request;
    case VMCTL_I2C_WRITE:
        request = value;
        break;
    case VMCTL_I2C_STOP:
        stops++;
        break;
    }
    return 0;
}

static uint32_t reply(uint64_t handle, uint8_t *dest, uint8_t *data,
                      uint32_t capacity)
{
    (void)handle;
    assert(capacity >= 2);
    replies++;
    *dest = 0x20;
    data[0] = request;
    data[1] = request;
    return request ? 2 : 0;
}

static void write_request(VMCTLI2C *s, uint8_t value)
{
    I2CSlave *dev = &s->parent_obj;
    assert(!vmctl_i2c_event(dev, I2C_START_SEND));
    assert(!vmctl_i2c_send(dev, value));
    assert(!vmctl_i2c_event(dev, I2C_START_RECV));
    assert(vmctl_i2c_recv(dev) == value);
    assert(!vmctl_i2c_event(dev, I2C_FINISH));
}

static void drain(VMCTLI2C *s)
{
    i2c_schedule_pending_master(s->bus);
    while (s->reply_bh->scheduled) {
        s->reply_bh->scheduled = false;
        vmctl_i2c_send_reply(s);
    }
    assert(!s->bus->bh && !requester.transfer_active);
    assert(QSIMPLEQ_EMPTY(&s->bus->pending_masters));
}

static void check_reply_queue(uint8_t depth)
{
    g_autofree VMCTLI2CReply *slots = g_new0(VMCTLI2CReply, depth);
    I2CBus bus = {0};
    QEMUBH bh = {0};
    VMCTLI2C s = {.transfer = transfer, .reply = reply, .bus = &bus,
                 .reply_bh = &bh, .replies = slots, .reply_depth = depth};
    I2CSlave *dev = &s.parent_obj;
    dev->address = 0x30;
    QSIMPLEQ_INIT(&bus.pending_masters);
    starts = stops = replies = 0;
    requester.used = 0;

    write_request(&s, 0);
    write_request(&s, 1);
    write_request(&s, 2);
    assert(replies == 3);
    drain(&s);
    assert(requester.used == 4);
    assert(requester.received[0] == 1 && requester.received[1] == 1);
    assert(requester.received[2] == 2 && requester.received[3] == 2);

    unsigned queued = 0;
    for (; queued < 16; queued++) {
        if (vmctl_i2c_event(dev, I2C_START_SEND)) {
            break;
        }
        assert(!vmctl_i2c_send(dev, 10 + queued));
        assert(!vmctl_i2c_event(dev, I2C_FINISH));
    }
    assert(queued == depth);
    assert(!vmctl_i2c_event(dev, I2C_FINISH));
    assert(starts == 3 + queued && stops == starts && replies == starts);

    /* A stale receive flag must not let FINISH overwrite a queued reply. */
    s.receiving = true;
    request = 99;
    assert(!vmctl_i2c_event(dev, I2C_FINISH));
    assert(s.reply_count == depth && replies == starts);
    assert(s.replies[s.reply_head].data[0] == 10);

    /* A reply address NACK frees its slot and lets the next reply proceed. */
    requester.reject_reply_address = true;
    drain(&s);
    assert(requester.used == 4 + 2 * (queued - 1));
    for (unsigned i = 1; i < queued; i++) {
        assert(requester.received[4 + 2 * (i - 1)] == 10 + i);
        assert(requester.received[5 + 2 * (i - 1)] == 10 + i);
    }

    write_request(&s, 30);
    vmctl_i2c_cancel_reply(&s);
    drain(&s);
    assert(requester.used == 4 + 2 * (queued - 1));

    write_request(&s, 31);
    write_request(&s, 32);
    i2c_schedule_pending_master(&bus);
    bh.scheduled = false;
    vmctl_i2c_send_reply(&s);
    assert(requester.transfer_active);
    vmctl_i2c_cancel_reply(&s);
    drain(&s);
    assert(requester.used == 4 + 2 * (queued - 1));

    write_request(&s, 33);
    drain(&s);
    assert(requester.received[requester.used - 2] == 33 && requester.received[requester.used - 1] == 33);
}

int main(void)
{
    check_reply_queue(VMCTL_I2C_DEFAULT_REPLY_DEPTH);
    check_reply_queue(3);
    return 0;
}
