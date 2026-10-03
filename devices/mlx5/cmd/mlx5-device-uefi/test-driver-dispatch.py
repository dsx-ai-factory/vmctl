#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Compile the pinned iPXE probe/remove dispatch with hardware operations mocked."""

import argparse
import os
from pathlib import Path
import shlex
import subprocess
import tempfile

PREFIX = r"""
#include <assert.h>
#include <errno.h>
#include <stddef.h>
#include <stdio.h>
struct pci_driver;
struct pci_device { struct pci_driver *driver; int capability, state, fail_probe; };
struct pci_device_id { unsigned int vendor, device; };
struct pci_driver {
    struct pci_device_id *ids;
    unsigned int id_count;
    int (*probe)(struct pci_device *);
    void (*remove)(struct pci_device *);
};
#define PCI_ROM(vendor, device, name, description, data) { vendor, device }
#define __pci_driver
#define DBG(...) do {} while (0)
static int queries, normal_removes, nodnic_removes;
static int shomron_nodnic_callbacks;
static int shomron_nodnic_is_supported(struct pci_device *pci) {
    queries++;
    return pci->capability;
}
static int golan_probe_normal(struct pci_device *pci) {
    if (pci->fail_probe) return -EIO;
    pci->state = 1;
    return 0;
}
static int flexboot_nodnic_probe(struct pci_device *pci, void *callbacks, void *unused) {
    (void)callbacks; (void)unused;
    if (pci->fail_probe) return -EIO;
    pci->state = 2;
    return 0;
}
static void golan_remove_normal(struct pci_device *pci) {
    assert(pci->state == 1 && "normal cleanup used with NODNIC private state");
    pci->state = 0;
    normal_removes++;
}
static void flexboot_nodnic_remove(struct pci_device *pci) {
    assert(pci->state == 2 && "NODNIC cleanup used with normal private state");
    pci->state = 0;
    nodnic_removes++;
}
"""

SUFFIX = r"""
int main(void) {
    struct pci_device nodnic = { .driver = &golan_driver, .capability = 1 };
    struct pci_device normal = { .driver = &golan_driver, .capability = 0 };
    struct pci_device failed = { .driver = &golan_driver, .capability = 1, .fail_probe = 1 };
    assert(nodnic.driver->probe(&nodnic) == 0);
    assert(normal.driver->probe(&normal) == 0);
    /* Teardown-time PCI query would now fail for NODNIC or report a different
     * mode for the normal device. Neither may influence cleanup dispatch. */
    nodnic.capability = 0;
    normal.capability = 1;
    int before = queries;
    nodnic.driver->remove(&nodnic);
    normal.driver->remove(&normal);
    assert(queries == before && "cleanup queried hardware capabilities");
    assert(nodnic_removes == 1 && normal_removes == 1);
    assert(failed.driver->probe(&failed) == -EIO);
    assert(failed.driver == &golan_driver && failed.state == 0);
    /* A failed probe must not poison a later successful normal probe. */
    failed.fail_probe = 0;
    failed.capability = 0;
    assert(failed.driver->probe(&failed) == 0);
    failed.driver->remove(&failed);
    assert(normal_removes == 2 && nodnic_removes == 1);
    puts("PASS: per-device cleanup survives capability changes and failed probes");
    return 0;
}
"""


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source", type=Path, help="iPXE src/drivers/infiniband/golan.c")
    args = parser.parse_args()
    source = args.source.read_text()
    # Compile the actual upstream dispatch and PCI registrations, not a copy of
    # their logic. The large hardware implementations above them are mocked.
    dispatch = source[source.index("static int golan_probe ( struct pci_device *pci ) {"):]
    forward = "static struct pci_driver golan_nodnic_driver;\n" if "golan_nodnic_driver" in dispatch else ""
    with tempfile.TemporaryDirectory(prefix="ipxe-driver-dispatch-") as directory:
        root = Path(directory)
        unit = root / "dispatch.c"
        binary = root / "dispatch-test"
        unit.write_text(PREFIX + forward + dispatch + SUFFIX)
        subprocess.run(shlex.split(os.environ.get("HOST_CC", "cc")) +
                       ["-std=c11", "-Wall", "-Wextra", "-Werror", str(unit), "-o", str(binary)], check=True)
        subprocess.run([str(binary)], check=True)


if __name__ == "__main__":
    main()
