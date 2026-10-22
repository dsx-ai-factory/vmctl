#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Check the upstream CUSE and ioctl interfaces, without opening the boot device."""
import argparse
import fcntl
import json
from pathlib import Path
import re
import stat
import struct
import time

SP3 = (1 << 16) | 0xC50
# Linux asm-generic _IOWR('R', operation, packed {uint32 addr; uint64 data}).
READ = (3 << 30) | (12 << 16) | (ord("R") << 8)
WRITE = READ | 1


def register(path, operation, value=0):
    message = bytearray(struct.pack("<IQ", SP3, value))
    with path.open("r+b", buffering=0) as handle:
        fcntl.ioctl(handle, operation, message, True)
    return struct.unpack("<IQ", message)[1]


def discover(expected, siblings):
    deadline = time.monotonic() + 60
    while True:
        devices = sorted(Path("/dev").glob("rshim[0-9]*/misc"))
        ready = len(devices) == 2 and all(
            all((p.parent / name).exists() and stat.S_ISCHR((p.parent / name).stat().st_mode)
                for name in ("boot", "console", "misc", "rshim"))
            and (Path("/sys/class/net") / ("tmfifo_net" + p.parent.name.removeprefix("rshim"))).exists()
            for p in devices
        )
        if ready:
            break
        if time.monotonic() >= deadline:
            raise RuntimeError(f"expected two RShim character-device sets, found {devices}")
        time.sleep(0.5)
    boards = {}
    for misc in devices:
        with misc.open("w") as handle:
            handle.write("DISPLAY_LEVEL 2\n")
        detail = misc.read_text()
        match = re.search(r"^DEV_NAME\s+pcie-([0-9a-f:.]+)", detail, re.MULTILINE)
        if not match or match[1] not in expected or match[1] in boards:
            raise RuntimeError(f"unexpected or duplicate board identity: {detail}")
        bdf = match[1]
        for name in ("boot", "console", "misc", "rshim"):
            path = misc.parent / name
            if not stat.S_ISCHR(path.stat().st_mode):
                raise RuntimeError(f"not a character device: {path}")
        pci = Path("/sys/bus/pci/devices") / bdf
        if (pci / "vendor").read_text().strip() != "0x15b3" or (pci / "device").read_text().strip() != "0xc2d4":
            raise RuntimeError(f"unexpected PCI identity for {bdf}")
        pci_class = (pci / "class").read_text().strip()
        if pci_class != "0x080100":
            raise RuntimeError(f"{bdf}: expected DMA-controller class 0x080100, found {pci_class}")
        interface = "tmfifo_net" + misc.parent.name.removeprefix("rshim")
        if not (Path("/sys/class/net") / interface).exists():
            raise RuntimeError(f"missing host TMFIFO interface: {interface}")
        boards[bdf] = {"device": str(misc.parent), "interface": interface, "misc": detail, "pci_class": pci_class}
        if siblings:
            pf = pci.with_name(bdf[:-1] + "0")
            if (pf / "vendor").read_text().strip() != "0x15b3" or (pf / "device").read_text().strip() != "0xa2dc":
                raise RuntimeError(f"missing sibling mlx5 PF for {bdf}")
            total_vfs = int((pf / "sriov_totalvfs").read_text())
            if total_vfs != 2:
                raise RuntimeError(f"{pf.name}: expected two available VFs, found {total_vfs}")
            boards[bdf]["mlx5_pf"] = pf.name
            boards[bdf]["sriov_totalvfs"] = total_vfs
    if set(boards) != set(expected):
        raise RuntimeError(f"board set mismatch: {boards.keys()}")
    return boards


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("stage", choices=("write", "verify"))
    parser.add_argument("--siblings", action="store_true")
    args = parser.parse_args()
    function = 2 if args.siblings else 0
    expected = {f"0000:08:00.{function}": 0x42, f"0000:09:00.{function}": 0x43}
    boards = discover(expected, args.siblings)
    if args.stage == "write":
        # Check both are independent even before daemon restart.
        for bdf, value in expected.items():
            register(Path(boards[bdf]["device"]) / "rshim", WRITE, value)
    for bdf, value in expected.items():
        actual = register(Path(boards[bdf]["device"]) / "rshim", READ)
        if actual != value:
            raise RuntimeError(f"{bdf}: scratchpad3={actual:#x}, expected {value:#x}")
        boards[bdf]["scratchpad3"] = actual
    print(json.dumps({"stage": args.stage, "boards": boards}, indent=2))


if __name__ == "__main__":
    main()
