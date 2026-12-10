#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
"""Retain AST2600 SPI DMA ownership until the guest releases it."""
import re
import sys
from pathlib import Path


TEST_CASE = """static void test_ast2600_spi_dma_grant(void)
{
    const uint32_t spi2_base = 0x1e631000;
    const uint32_t intr_ctrl = spi2_base + 0x08;
    const uint32_t dma_ctrl = spi2_base + 0x80;
    const uint32_t dma_flash = spi2_base + 0x84;
    const uint32_t dma_len = spi2_base + 0x8c;
    const uint32_t dma_checksum = spi2_base + 0x90;
    const uint32_t ownership = BIT(31) | BIT(30);
    const uint32_t done = BIT(11);
    const uint32_t start = BIT(2) | BIT(0);
    const uint32_t flash = 0x50000000;
    QTestState *qts = qtest_init("-machine ast2600-evb "
                                 "-device mx66l1g45g,bus=ssi.2");

    qtest_writel(qts, dma_ctrl, 0xAEED0000);
    for (unsigned int i = 0; i < 2; i++) {
        uint32_t addr = flash + 4 * i;

        qtest_writel(qts, dma_flash, addr);
        qtest_writel(qts, dma_len, 3);
        qtest_writel(qts, dma_ctrl, start);
        g_assert_cmphex(qtest_readl(qts, intr_ctrl) & done, ==, done);
        g_assert_cmphex(qtest_readl(qts, dma_checksum), ==,
                        qtest_readl(qts, addr));

        qtest_writel(qts, dma_ctrl, 0);
        g_assert_cmphex(qtest_readl(qts, dma_ctrl), ==, ownership);
        g_assert_cmphex(qtest_readl(qts, intr_ctrl) & done, ==, 0);
        g_assert_cmphex(qtest_readl(qts, dma_checksum), ==, 0);
    }

    qtest_writel(qts, dma_ctrl, 0xDEEA0000);
    g_assert_cmphex(qtest_readl(qts, dma_ctrl) & ownership, ==, 0);

    qtest_writel(qts, dma_ctrl, start);
    g_assert_cmphex(qtest_readl(qts, intr_ctrl) & done, ==, 0);
    qtest_quit(qts);
}"""


def insert_before(source, anchor, addition):
    matches = list(re.finditer(anchor, source, re.MULTILINE))
    if len(matches) != 1:
        raise ValueError(f"Expected one QEMU source anchor: {anchor}")
    offset = matches[0].start()
    return source[:offset] + addition + source[offset:]


def update_dma_control(source):
    control = re.compile(r"(^static void aspeed_2600_smc_dma_ctrl\([^\n]*\)\n{\n)"
                         r"(.*?)^}", re.MULTILINE | re.DOTALL)
    matches = list(control.finditer(source))
    if len(matches) != 1:
        raise ValueError("Expected one AST2600 SPI DMA control handler")
    start, end = matches[0].span(2)
    body = source[start:end].splitlines(keepends=True)
    ownership_writes = [i for i, line in enumerate(body)
                        if "DMA_CTRL_REQUEST" in line and "DMA_CTRL_GRANT" in line]
    diagnostics = [i for i, line in enumerate(body) if "aspeed_smc_error(" in line]
    if len(ownership_writes) != 4 or len(diagnostics) != 1:
        raise ValueError("Unexpected QEMU SPI DMA ownership handling")

    initialize, request, release, complete = ownership_writes
    if (initialize != 1 or not body[0].lstrip().startswith("/*")
            or not body[initialize].lstrip().startswith("dma_ctrl |=")
            or "|=" not in body[request] or "&=" not in body[release]
            or body[release].strip() != body[complete].strip()):
        raise ValueError("Unexpected ordering of QEMU SPI DMA ownership writes")

    # Keep request and release decoding ahead of the ordinary register write.
    body[0] = "    const uint32_t ownership = DMA_CTRL_REQUEST | DMA_CTRL_GRANT;\n"
    body[initialize] = ""
    for offset, replacement in ((request, "ownership"), (release, "~ownership")):
        assignment, equals, _ = body[offset].partition("=")
        body[offset] = f"{assignment}{equals} {replacement};\n"
    body[diagnostics[0]] = ""  # The grant check already reports the failure.
    body[complete] = ""
    rewritten = insert_before(
        "".join(body),
        r"^    aspeed_smc_dma_ctrl\(",
        "    /* DMA completion and engine reset do not release SPI DMA ownership. */\n"
        "    dma_ctrl = (dma_ctrl & ~ownership) | (s->regs[R_DMA_CTRL] & ownership);\n",
    )
    return source[:start] + rewritten + source[end:]


def prepare(root):
    driver = root / "hw/ssi/aspeed_smc.c"
    tests = root / "tests/qtest/aspeed_smc-test.c"
    driver_source = update_dma_control(driver.read_text())
    test_source = insert_before(tests.read_text(), r"^static void test_ast1030_evb\(",
                                TEST_CASE + "\n\n")
    test_source = insert_before(test_source, r"^    test_ast1030_evb\(",
                                '    qtest_add_func("/ast2600/smc/spi-dma-grant",\n'
                                '                   test_ast2600_spi_dma_grant);\n')
    driver.write_text(driver_source)
    tests.write_text(test_source)


if __name__ == "__main__":
    prepare(Path(sys.argv[1]))
