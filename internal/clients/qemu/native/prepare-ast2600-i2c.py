#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
"""Enable AST2600 packet-buffer I2C receive, reset the controller's global registers, and register the QEMU test."""

from hashlib import sha256
from pathlib import Path
import sys


def transform(root):
    test_name = Path("tests/qtest/aspeed_i2c-target-test.c")
    test_path = root / test_name
    if test_path.exists():
        raise ValueError(f"QEMU test file already exists: {test_path}")
    updates = {test_path: Path(__file__).with_name("ast2600-i2c-target-test.inc").read_bytes()}
    for name, fingerprint, replacements in EDITS:
        path = root / name
        original = path.read_bytes()
        if sha256(original).hexdigest() != fingerprint:
            raise ValueError(f"unexpected pinned source contents: {path}")
        lines = original.decode().splitlines(keepends=True)
        rewritten = []
        cursor = 0
        for first, stop, fragments in replacements:
            rewritten.extend(lines[cursor:first - 1])
            for fragment in fragments:
                if isinstance(fragment, str):
                    rewritten.append(fragment)
                else:
                    first_copy, stop_copy, indent = fragment
                    for line in lines[first_copy - 1:stop_copy - 1]:
                        rewritten.append(" " * indent + line.lstrip(" ") if indent is not None else line)
            cursor = stop - 1
        rewritten.extend(lines[cursor:])
        updates[path] = "".join(rewritten).encode()
    for path, contents in updates.items():
        path.write_bytes(contents)


# Locations use one-based, half-open line ranges in the checksum-verified input.
# A tuple copies lines at build time, with an optional indentation override.
EDITS = (
    (
        'hw/i2c/aspeed_i2c.c',
        '91e94b9a3d414860f3fa214e322d0cdced199e07dc70bb857b35ce03abdcfeef',
        (
            # Drive the shared IRQ from both interrupt status and enable registers.
            (81, 82, (
                """/* Both packet engines drive the same level-sensitive interrupt. */
static void aspeed_i2c_bus_update_packet_irq(AspeedI2CBus *bus)
""",
            )),
            (84, 91, (
                """    bool pending = (bus->regs[R_I2CM_INTR_STS] & bus->regs[R_I2CM_INTR_CTRL]) ||
                   (bus->regs[R_I2CS_INTR_STS] & bus->regs[R_I2CS_INTR_CTRL]);
    bus->controller->intr_status = deposit32(bus->controller->intr_status,
                                             bus->id, 1, pending);
    qemu_set_irq(aic->bus_get_irq(bus), pending);
""",
            )),
            # Expose the command state when the controller is busy.
            (168, 168, (
                """        value = bus->regs[R_I2CM_CMD];
""",
            )),
            # Recompute the IRQ when either packet engine changes its interrupt state.
            (653, 653, (
                """        aspeed_i2c_bus_update_packet_irq(bus);
""",
            )),
            (662, 667, (
                """            aspeed_i2c_bus_update_packet_irq(bus);
""",
            )),
            (681, 685, (
                """        aspeed_i2c_bus_update_packet_irq(bus);
""",
            )),
            (798, 798, (
                """        aspeed_i2c_bus_update_packet_irq(bus);
""",
            )),
            (804, 805, (
                """                bool parked = ARRAY_FIELD_EX32(bus->regs, I2CS_INTR_STS,
                                               SLAVE_PARKING_STS) == 1;
                bus->regs[R_I2CS_INTR_STS] &= 0xc0000000;
                if (parked && SHARED_ARRAY_FIELD_EX32(bus->regs, R_I2CS_CMD, RX_BUFF_EN)) {
                    SHARED_ARRAY_FIELD_DP32(bus->regs, R_I2CC_POOL_CTRL, RX_COUNT, 0);
""",
                (915, 916, 20),
                """                }
""",
            )),
            (809, 814, (
                """        aspeed_i2c_bus_update_packet_irq(bus);
""",
            )),
            # Return the controller to its default register layout on a reset.
            (1166, 1166, (
                """    /* A SoC reset returns the controller to its default register layout. */
    s->ctrl_global = 0;
    s->new_clk_divider = 0;
""",
            )),
            # Match enabled target addresses and select packet-buffer receive.
            (1373, 1373, (
                """/* The new register interface packs three independently enabled addresses. */
static bool aspeed_i2c_slave_match(I2CSlave *slave, uint8_t address,
                                   bool broadcast, I2CNodeList *current)
{
    AspeedI2CBus *bus = ASPEED_I2C_BUS(qdev_get_parent_bus(DEVICE(slave))->parent);
    uint32_t addresses = bus->regs[R_I2CS_DEV_ADDR];
    bool match = slave->address == address;

    if (aspeed_i2c_is_new_mode(bus->controller) && (addresses & 0x808080)) {
        match = false;
        for (unsigned slot = 0; slot < 3; slot++) {
            if (extract32(addresses, slot * 8, 8) == (0x80 | address)) {
                bus->regs[R_I2CS_INTR_STS] = deposit32(bus->regs[R_I2CS_INTR_STS],
                                                       30, 2, slot);
                match = true;
                break;
            }
        }
    }
    if (!match && !broadcast) {
        return false;
    }
    I2CNode *node = g_new(I2CNode, 1);
    node->elt = slave;
    QLIST_INSERT_HEAD(current, node, next);
    return true;
}

static bool aspeed_i2c_target_pool_mode(AspeedI2CBus *bus)
{
    return ARRAY_FIELD_EX32(bus->regs, I2CS_CMD, PKT_MODE_EN) &&
           !SHARED_ARRAY_FIELD_EX32(bus->regs, R_I2CS_CMD, RX_DMA_EN);
}

static void aspeed_i2c_target_wait_for_buffer(AspeedI2CBus *bus)
{
    ARRAY_FIELD_DP32(bus->regs, I2CS_INTR_STS, SLAVE_PARKING_STS, 1);
""",
                (1394, 1395, 4),
                """    SHARED_ARRAY_FIELD_DP32(bus->regs, R_I2CS_CMD, RX_BUFF_EN, 0);
    aspeed_i2c_bus_update_packet_irq(bus);
}

""",
            )),
            (1380, 1380, (
                """        if (aspeed_i2c_target_pool_mode(bus)) {
            SHARED_ARRAY_FIELD_DP32(bus->regs, R_I2CC_POOL_CTRL, RX_COUNT, 0);
""",
                (1395, 1396, 12),
                """            aspeed_i2c_target_wait_for_buffer(bus);
            break;
        }
""",
            )),
            (1395, 1396, (
                """        if (!aspeed_i2c_target_pool_mode(bus)) {
""",
                (1395, 1396, 12),
                """        }
""",
            )),
            (1398, 1399, (
                """        aspeed_i2c_bus_update_packet_irq(bus);
""",
            )),
            # Park after each receive buffer fills so the guest can re-arm it.
            (1453, 1453, (
                """    if (aspeed_i2c_target_pool_mode(bus)) {
        unsigned count = SHARED_ARRAY_FIELD_EX32(bus->regs, R_I2CC_POOL_CTRL, RX_COUNT);
        unsigned size = 1 + SHARED_ARRAY_FIELD_EX32(bus->regs, R_I2CC_POOL_CTRL, RX_SIZE);
        unsigned limit = MIN(size, 16);
        if (count >= limit) {
            return;
        }
        bus->pool[16 + count++] = data;
        SHARED_ARRAY_FIELD_DP32(bus->regs, R_I2CC_POOL_CTRL, RX_COUNT, count);
        if (count == limit) {
""",
                (1397, 1398, 12),
                """            aspeed_i2c_target_wait_for_buffer(bus);
        } else {
""",
                (1461, 1462, 12),
                """        }
        return;
    }

""",
            )),
            (1490, 1490, (
                """    sc->match_and_add = aspeed_i2c_slave_match;
""",
            )),
        ),
    ),
    (
        'tests/qtest/meson.build',
        '8f300a62171bf4cc957b10bf849336f1cf200b0499909d01d94423d7bf24c6a9',
        (
            # Include the target-receive regression in the ARM QEMU test suite.
            (226, 226, (
                """   'aspeed_i2c-target-test',
""",
            )),
            (229, 229, (
                """   'aspeed_i2c-target-test',
""",
            )),
        ),
    ),
)


if __name__ == "__main__":
    try:
        transform(Path(sys.argv[1]))
    except (IndexError, OSError, ValueError) as error:
        sys.exit(str(error))
