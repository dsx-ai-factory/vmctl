/*
 * AST2600 multi-address target reception using the QEMU I2C echo device,
 * and the controller's register layout after a reset.
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: MIT
 */
#include "qemu/osdep.h"
#include "libqtest.h"

#define GLOBAL 0x1e78a000
#define BUS9   (GLOBAL + 0x500)
#define BUS9_IRQ (110 + 9) /* AST2600 I2C SPI base plus bus index */
#define POOL9  (GLOBAL + 0xc00 + 9 * 32)
#define PKT_DONE (1U << 16)
#define SLOT3 (2U << 30)
#define PARK_RX (1U << 24)
#define TRIGGER 0x70000

static uint32_t wait_status(QTestState *s, uint32_t bits)
{
    for (unsigned i = 0; i < 1000; i++) {
        uint32_t status = qtest_readl(s, BUS9 + 0x24);
        if ((status & bits) == bits) {
            return status;
        }
    }
    g_error("target did not signal %#x", bits);
}

static void test_slot3_receive(void)
{
    QTestState *s = qtest_init("-machine ast2600-evb "
                               "-device i2c-echo,bus=aspeed.i2c.bus.9,address=0x42");
    qtest_irq_intercept_in(s, "/machine/soc/a7mpcore/gic");
    qtest_writel(s, GLOBAL + 0xc, 6);
    qtest_writel(s, BUS9, 3);
    qtest_writel(s, BUS9 + 0x40, 0xa00000);
    qtest_writel(s, BUS9 + 0x10, PKT_DONE);
    qtest_writel(s, BUS9 + 0x20, PKT_DONE);
    qtest_writel(s, BUS9 + 0x28, TRIGGER);

    /* The echo target takes a return address followed by two data bytes. */
    qtest_writel(s, POOL9, 0xbbaa20);
    qtest_writel(s, BUS9 + 0xc, 2 << 8);
    qtest_writel(s, BUS9 + 0x18, 0x42010063);
    g_assert_cmphex(wait_status(s, PARK_RX | PKT_DONE | 0x80) >> 30, ==, 2);
    /* Arm a single-byte buffer, forcing the guest to re-arm between bytes. */
    for (unsigned i = 0; i < 2; i++) {
        qtest_writel(s, BUS9 + 0xc, 0);
        qtest_writel(s, BUS9 + 0x28, TRIGGER | (1 << 7));
        qtest_writel(s, BUS9 + 0x24, PKT_DONE);
        g_assert_cmphex(wait_status(s, SLOT3 | PARK_RX | PKT_DONE | 4) >> 30, ==, 2);
        g_assert_cmphex(qtest_readb(s, POOL9 + 16), ==, i ? 0xbb : 0xaa);
        g_assert_cmpuint(qtest_readl(s, BUS9 + 0xc) >> 24, ==, 1);
    }
    qtest_writel(s, BUS9 + 0x28, TRIGGER | (1 << 7));
    qtest_writel(s, BUS9 + 0x24, PKT_DONE);
    wait_status(s, PKT_DONE | (1 << 4));
    g_assert_cmphex(qtest_readl(s, BUS9 + 0x14) & PKT_DONE, ==, PKT_DONE);
    g_assert_true(qtest_get_irq(s, BUS9_IRQ));

    /* Mask both pending completions, then enable each without new traffic. */
    qtest_writel(s, BUS9 + 0x10, 0);
    g_assert_true(qtest_get_irq(s, BUS9_IRQ));
    qtest_writel(s, BUS9 + 0x20, 0);
    g_assert_false(qtest_get_irq(s, BUS9_IRQ));
    qtest_writel(s, BUS9 + 0x10, PKT_DONE);
    g_assert_true(qtest_get_irq(s, BUS9_IRQ));
    qtest_writel(s, BUS9 + 0x20, PKT_DONE);

    /* Acknowledge the controller first. The target still owns the line. */
    qtest_writel(s, BUS9 + 0x14, PKT_DONE);
    g_assert_true(qtest_get_irq(s, BUS9_IRQ));
    qtest_writel(s, BUS9 + 0x24, PKT_DONE);
    g_assert_false(qtest_get_irq(s, BUS9_IRQ));
    qtest_quit(s);
}

/*
 * Firmware that drives the legacy register layout must find it after a
 * reset, whatever layout the previous boot selected.
 */
static void test_reset_restores_register_layout(void)
{
    QTestState *s = qtest_init("-machine ast2600-evb");

    qtest_writel(s, GLOBAL + 0xc, 6);
    qtest_writel(s, GLOBAL + 0x10, 0x1234);
    g_assert_cmphex(qtest_readl(s, GLOBAL + 0xc), ==, 6);
    g_assert_cmphex(qtest_readl(s, GLOBAL + 0x10), ==, 0x1234);
    qtest_system_reset(s);
    g_assert_cmphex(qtest_readl(s, GLOBAL + 0xc), ==, 0);
    /* The clock divider is readable in the new layout only. */
    qtest_writel(s, GLOBAL + 0xc, 4);
    g_assert_cmphex(qtest_readl(s, GLOBAL + 0x10), ==, 0);
    qtest_quit(s);
}

int main(int argc, char **argv)
{
    g_test_init(&argc, &argv, NULL);
    if (qtest_has_device("i2c-echo") && qtest_has_machine("ast2600-evb")) {
        qtest_add_func("/aspeed/i2c/slot3-packet-receive", test_slot3_receive);
    }
    if (qtest_has_machine("ast2600-evb")) {
        qtest_add_func("/aspeed/i2c/reset-register-layout",
                       test_reset_restores_register_layout);
    }
    return g_test_run();
}
