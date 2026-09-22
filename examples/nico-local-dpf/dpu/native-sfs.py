#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Reconcile the DPU's Ethernet SF pool through stock devlink and native sysfs."""
import hashlib
import json
from pathlib import Path
import subprocess
import sys
import time

def run(*args):
    return subprocess.check_output(args, text=True).strip()


def ports():
    return json.loads(run("devlink", "-j", "port", "show"))["port"]


def ensure_pool(parent):
    device = f"pci/{parent.name}"
    inventory = json.loads(run("devlink", "-j", "resource", "show", device))
    capacities = [resource["size"] for resource in inventory["resources"][device]
                  if resource["name"] == "max_local_SFs"]
    if len(capacities) != 1 or type(capacities[0]) is not int or capacities[0] <= 0:
        raise ValueError(f"Expected one positive max_local_SFs capacity for {device}")
    count = capacities[0]
    for number in range(count):
        ensure_sf(parent, number)
    return count


def wait_for(description, query):
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        result = query()
        if result:
            return result
        time.sleep(0.2)
    raise RuntimeError(f"Timed out waiting for {description}")


def sf_aux(parent, number):
    for path in parent.glob("mlx5_core.sf.*"):
        if int((path / "sfnum").read_text()) == number:
            return path
    return None


def ensure_sf(parent, number):
    device = f"pci/{parent.name}"
    inventory = ports()
    matches = [(name, info) for name, info in inventory.items()
               if name.startswith(device + "/") and info.get("flavour") == "pcisf"
               and info.get("sfnum") == number]
    if len(matches) > 1:
        raise RuntimeError(f"Multiple native SF ports have number {number}")
    if not matches:
        run("devlink", "port", "add", device, "flavour", "pcisf", "pfnum", "0", "sfnum", str(number))
        inventory = ports()
        matches = [(name, info) for name, info in inventory.items()
                   if name.startswith(device + "/") and info.get("sfnum") == number]
    if len(matches) != 1:
        raise RuntimeError(f"Native SF {number} was not created")
    port, info = matches[0]
    if info.get("function", {}).get("opstate") == "attached":
        # CNI may own the endpoint in another namespace. Never reload it or
        # create a replacement based on its absence in the root namespace.
        return
    # Recent kernels register the uplink's devlink port on mlx5_core.eth.N.
    # Its netdev still belongs to the PCI PF in sysfs; scope discovery there
    # instead of assuming that the devlink handle starts with the PCI address.
    physical = [v["netdev"] for v in inventory.values()
                if v.get("flavour") == "physical"
                and (parent / "net" / v["netdev"] / "address").is_file()]
    if len(physical) != 1:
        raise RuntimeError("Expected one native DPU uplink representor")
    parent_mac = (parent / "net" / physical[0] / "address").read_text().strip()
    mac = bytearray(hashlib.sha256(f"{parent_mac}/sf/{number}".encode()).digest()[:6])
    mac[0] = (mac[0] | 2) & 0xfe
    run("devlink", "port", "function", "set", port, "hw_addr", ":".join(f"{v:02x}" for v in mac))
    run("devlink", "port", "function", "set", port, "state", "active")
    aux = wait_for(f"SF {number} auxiliary device", lambda: sf_aux(parent, number))
    handle = f"auxiliary/{aux.name}"
    wait_for(f"SF {number} devlink registration",
             lambda: handle in json.loads(run("devlink", "-j", "dev", "show"))["dev"])
    run("devlink", "dev", "param", "set", handle, "name", "enable_eth", "value", "true", "cmode", "driverinit")
    run("devlink", "dev", "reload", handle)
    wait_for(f"SF {number} Ethernet interface", lambda: list(aux.glob("net/*")))
    if (aux / "driver").resolve().name != "mlx5_core.sf":
        raise RuntimeError(f"SF {number} is not using the native auxiliary driver")
    wait_for(f"SF {number} attached state", lambda: ports()[port]["function"]["opstate"] == "attached")
    # udev can rename ethN after the auxiliary driver has attached. Wait for
    # its rules, then discover the final name before invoking netdev commands.
    run("udevadm", "settle", "--timeout=30")
    net = list(aux.glob("net/*"))
    if len(net) != 1:
        raise RuntimeError(f"Ambiguous Ethernet interfaces for SF {number}: {net}")
    # This software-forwarding lab needs one queue per SF. The native default
    # scales RX buffers by guest CPUs, exhausting an 8 GiB DPU with 63 jumbo
    # endpoints. Set the OS queue policy before allocating those buffers.
    run("ethtool", "-L", net[0].name, "combined", "1")
    for interface in (net[0].name, ports()[port]["netdev"]):
        run("ip", "link", "set", "dev", interface, "mtu", "9216", "up")


def main():
    # The image-build VM has no DPU uplinks or device. The deployed DPU does.
    if not Path("/sys/class/net/p0").exists():
        return
    pfs = [p for p in Path("/sys/bus/pci/devices").iterdir()
           if (p / "vendor").read_text().strip() == "0x15b3"
           and (p / "device").read_text().strip() == "0xa2d6"]
    if len(pfs) != 1:
        raise RuntimeError(f"Expected one mlx5 DPU client, found {len(pfs)}")
    if Path("/sys/module/mlx5_ib").exists():
        run("rmmod", "mlx5_ib")
    run("devlink", "dev", "eswitch", "set", f"pci/{pfs[0].name}", "mode", "switchdev")
    count = ensure_pool(pfs[0])
    print(f"{count} native Ethernet SFs ready (device-reported capacity)", flush=True)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, TypeError, RuntimeError, subprocess.CalledProcessError) as error:
        print(f"Cannot prepare native Ethernet SFs\n  system error: {error}", file=sys.stderr)
        sys.exit(1)
