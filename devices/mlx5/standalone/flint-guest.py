#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Compare unchanged MFT flint output with the device-owned factory identity."""
from pathlib import Path
import re
import subprocess
import sys


def run(*args):
    return subprocess.run(args, check=True, text=True, stdout=subprocess.PIPE,
                          stderr=subprocess.STDOUT, timeout=30).stdout


def query(device, expected):
    output = run("flint", "-d", device.name, "q", "full")
    print(output, flush=True)
    match = re.search(r"^\s*Base MAC:\s*([0-9a-fA-F:]+)", output, re.MULTILINE)
    assert match and match[1].replace(":", "").lower() == expected, output
    assert re.search(r"^\s*PSID:\s+VMCTL_SOFTWARE\s*$", output, re.MULTILINE), output


def main():
    expected = sys.argv[1].replace(":", "").lower()
    assert re.fullmatch(r"[0-9a-f]{12}", expected), expected
    devices = [p for p in Path("/sys/bus/pci/devices").iterdir()
               if (p / "vendor").read_text().strip() == "0x15b3"
               and (p / "device").read_text().strip() == "0xa2dc"]
    assert len(devices) == 1, devices
    device = devices[0]
    query(device, expected)
    if len(sys.argv) > 2 and sys.argv[2] == "override":
        interfaces = list((device / "net").iterdir())
        assert len(interfaces) == 1, interfaces
        interface = interfaces[0].name
        original = (interfaces[0] / "address").read_text().strip()
        override = "02:fa:ce:00:00:7e"
        assert original != override
        try:
            run("ip", "link", "set", "dev", interface, "address", override)
            assert (interfaces[0] / "address").read_text().strip() == override
            query(device, expected)
        finally:
            run("ip", "link", "set", "dev", interface, "address", original)
    print(f"MLX5_FLINT_FACTORY_MAC_PASSED bdf={device.name} mac={expected}")


if __name__ == "__main__":
    main()
