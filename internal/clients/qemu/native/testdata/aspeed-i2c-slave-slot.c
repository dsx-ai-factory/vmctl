/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: MIT
 */
#include "qemu/osdep.h"
#include "qemu/module.h"
#undef type_init
#define type_init(function)
/* The configured release tree carries aspeed-i2c-slave-slot.patch. */
#include "hw/i2c/aspeed_i2c.c"

static I2CSlave *updated;
static unsigned address = 0x100;

void i2c_slave_set_address(I2CSlave *dev, uint8_t value)
{
    updated = dev;
    address = value;
}

static unsigned slave_address(uint32_t value)
{
    static I2CSlave slave;
    static AspeedI2CBus bus;

    bus.slave = &slave;
    bus.regs[R_I2CS_DEV_ADDR] = value;
    address = 0x100;
    aspeed_i2c_bus_new_update_slave_addr(&bus);
    assert(updated == &slave);
    return address;
}

int main(void)
{
    /* Firmware that registers only the third slot: 0x20 with enable bit 23. */
    assert(slave_address(0x00a00000) == 0x20);
    assert(slave_address(0x00009800) == 0x18);
    /* The enable bit is not part of the address. */
    assert(slave_address(0x00000090) == 0x10);
    /* One modelled slave: the first enabled slot answers. */
    assert(slave_address(0x00a09890) == 0x10);
    assert(slave_address(0x00a09810) == 0x18);
    assert(slave_address(0x00a01810) == 0x20);
    /* No enable bit keeps the earlier first-slot behaviour. */
    assert(slave_address(0x00201832) == 0x32);
    assert(slave_address(0) == 0);
    return 0;
}
