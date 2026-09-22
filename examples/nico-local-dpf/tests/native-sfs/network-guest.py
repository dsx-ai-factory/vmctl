#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Ensure networkd leaves native mlx5 ports to DPF/CNI, including after reload."""
import json
import subprocess
import sys


def check():
    inventory = json.loads(subprocess.check_output(
        ["networkctl", "--json=short", "status", "--all"], text=True))
    native = [link for link in inventory["Interfaces"]
              if link.get("Driver") in ("mlx5_core", "mlx5e_rep")]
    if not native or not any(link["Driver"] == "mlx5e_rep" for link in native):
        raise RuntimeError("Expected native mlx5 endpoints and representors")
    for link in native:
        if link["AdministrativeState"] != "unmanaged":
            raise RuntimeError(f"networkd manages native port {link['Name']}: "
                               f"{link['AdministrativeState']} via {link.get('NetworkFile')}")
        if any(address.get("ConfigSource", "").startswith("DHCP")
               for address in link.get("Addresses", [])):
            raise RuntimeError(f"Native port {link['Name']} has a networkd DHCP address")
    management = [link for link in inventory["Interfaces"]
                  if link.get("Driver") == "virtio_net" and link.get("IPv4AddressState") == "routable"]
    if not management:
        raise RuntimeError("No managed virtio interface retains IPv4 connectivity")
    print(f"All {len(native)} native mlx5 ports are unmanaged; management IPv4 remains active")


if __name__ == "__main__":
    try:
        check()
    except (OSError, ValueError, KeyError, RuntimeError, subprocess.CalledProcessError) as error:
        print(f"Native port network ownership failed\n  system error: {error}", file=sys.stderr)
        sys.exit(1)
