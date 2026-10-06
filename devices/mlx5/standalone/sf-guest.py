#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Native Ethernet SF lifecycle and software OVS acceptance in a disposable DPU."""
import errno
import json
import pathlib
import subprocess
import sys
import time


def run(*args):
    return subprocess.check_output(args, text=True).strip()


def ports():
    return json.loads(run("devlink", "-j", "port", "show"))["port"]


def wait_for(description, query):
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        result = query()
        if result:
            return result
        time.sleep(0.2)
    raise RuntimeError(f"timed out waiting for {description}")


def sf_aux(number, root=pathlib.Path("/sys/bus/auxiliary/devices")):
    for path in root.glob("mlx5_core.sf.*"):
        try:
            sfnum = int((path / "sfnum").read_text())
        except OSError as error:
            if error.errno not in (errno.ENOENT, errno.ENODEV):
                raise
            print(f"warning: SF disappeared during discovery: {path}", file=sys.stderr)
            continue
        if sfnum == number:
            return path
    return None


def add_sf(device, number):
    run("devlink", "port", "add", device, "flavour", "pcisf", "pfnum", "0", "sfnum", str(number))
    return next(name for name, info in ports().items()
                if name.startswith(device + "/") and info.get("sfnum") == number)


def activate(port, number):
    mac = f"02:00:00:00:01:{number:02x}"
    run("devlink", "port", "function", "set", port, "hw_addr", mac)
    run("devlink", "port", "function", "set", port, "state", "active")
    aux = wait_for(f"SF {number} auxiliary device", lambda: sf_aux(number))
    wait_for(f"SF {number} devlink registration", lambda:
             f"auxiliary/{aux.name}" in json.loads(run("devlink", "-j", "dev", "show"))["dev"])
    run("devlink", "dev", "param", "set", f"auxiliary/{aux.name}",
        "name", "enable_eth", "value", "true", "cmode", "driverinit")
    run("devlink", "dev", "reload", f"auxiliary/{aux.name}")
    net = wait_for(f"SF {number} Ethernet device", lambda: list(aux.glob("net/*")))
    if len(net) != 1:
        raise RuntimeError(f"ambiguous SF network device: {net}")
    if (net[0] / "address").read_text().strip() != mac:
        raise RuntimeError("SF driver did not read its device-owned MAC")
    if (aux / "driver").resolve().name != "mlx5_core.sf":
        raise RuntimeError("SF is not bound to the native auxiliary driver")
    wait_for(f"SF {number} attached state", lambda:
             ports()[port]["function"]["opstate"] == "attached")
    rep = ports()[port]["netdev"]
    run("ethtool", "-i", net[0].name)
    run("ethtool", "-i", rep)
    return net[0].name, rep


def remove(port, number):
    run("devlink", "port", "function", "set", port, "state", "inactive")
    wait_for(f"SF {number} detach", lambda: sf_aux(number) is None)
    run("devlink", "port", "del", port)
    if port in ports():
        raise RuntimeError("deleted SF still exists")


def ping(source, target):
    print(run("ip", "netns", "exec", f"mlx5-sf{source}",
              "ping", "-c", "4", "-W", "3", f"198.18.10.{target}"), flush=True)
    print(run("ip", "netns", "exec", f"mlx5-sf{source}",
              "ping", "-c", "3", "-W", "3", "-M", "do", "-s", "9188",
              f"198.18.10.{target}"), flush=True)


def tcp(source, target):
    server = subprocess.Popen(["ip", "netns", "exec", f"mlx5-sf{target}",
                               "python3", "/tmp/mlx5-traffic.py", "serve", f"198.18.10.{target}"])
    try:
        wait_for("TCP listener", lambda: run("ip", "netns", "exec", f"mlx5-sf{target}",
                                            "ss", "-H", "-ltn", "sport", "=", ":15201"))
        print(run("ip", "netns", "exec", f"mlx5-sf{source}", "python3",
                  "/tmp/mlx5-traffic.py", "test", f"198.18.10.{target}"), flush=True)
        if server.wait(timeout=5) != 0:
            raise RuntimeError("SF TCP server failed")
    finally:
        if server.poll() is None:
            server.terminate()
            server.wait(timeout=5)


def main():
    pf = [p for p in pathlib.Path("/sys/bus/pci/devices").iterdir()
          if (p / "vendor").read_text().strip() == "0x15b3"
          and (p / "device").read_text().strip() == "0xa2dc"]
    if len(pf) != 1:
        raise RuntimeError(f"expected one DPU client PF, got {pf}")
    device = f"pci/{pf[0].name}"
    # The model implements Ethernet, not RDMA. mlx5_ib registers representors
    # independently of the enable_rdma devlink parameter on this kernel.
    pathlib.Path("/etc/modprobe.d/mlx5-ethernet-only.conf").write_text("blacklist mlx5_ib\n")
    if pathlib.Path("/sys/module/mlx5_ib").exists():
        run("rmmod", "mlx5_ib")
    run("devlink", "dev", "eswitch", "set", device, "mode", "switchdev")
    resources = json.loads(run("devlink", "-j", "resource", "show", device))
    capacities = [r["size"] for r in resources["resources"][device] if r["name"] == "max_local_SFs"]
    if len(capacities) != 1 or type(capacities[0]) is not int or capacities[0] < 2:
        raise RuntimeError("expected device-reported capacity for at least two SFs")
    capacity = capacities[0]
    print(f"Native SF allocation capacity: {capacity}", flush=True)
    run("ovs-vsctl", "set", "Open_vSwitch", ".", "other_config:hw-offload=false")
    run("ovs-vsctl", "add-br", "mlx5-sfs")
    run("ip", "link", "set", "mlx5-sfs", "up")
    # Exercise allocation capacity through the real kernel driver.
    allocated = {n: add_sf(device, n) for n in range(1, capacity + 1)}
    overflow = subprocess.run(["devlink", "port", "add", device, "flavour", "pcisf",
                               "pfnum", "0", "sfnum", str(capacity + 1)], capture_output=True, text=True)
    if overflow.returncode == 0:
        raise RuntimeError("SF allocation exceeded advertised capacity")
    # Exercise shared MSI-X and per-SF HCA resources at the advertised limit,
    # not only the parent's allocation bookkeeping.
    for number, port in allocated.items():
        activate(port, number)
        print(f"SF {number}: native Ethernet driver attached", flush=True)
    for number in range(3, capacity + 1):
        remove(allocated.pop(number), number)
    print("MLX5_NATIVE_SF_CAPACITY_PASSED", flush=True)
    for cycle in range(2):
        reps = {}
        for number in (1, 2):
            port = allocated[number]
            net, rep = activate(port, number)
            reps[number] = rep
            run("ip", "netns", "add", f"mlx5-sf{number}")
            run("ip", "link", "set", net, "netns", f"mlx5-sf{number}")
            run("ip", "-n", f"mlx5-sf{number}", "link", "set", "lo", "up")
            run("ip", "-n", f"mlx5-sf{number}", "address", "add", f"198.18.10.{number}/24", "dev", net)
            run("ip", "-n", f"mlx5-sf{number}", "link", "set", net, "mtu", "9216", "up")
            run("ovs-vsctl", "add-port", "mlx5-sfs", rep)
            run("ip", "link", "set", rep, "mtu", "9216", "up")
        print(run("devlink", "port", "show"), flush=True)
        ping(1, 2)
        ping(2, 1)
        tcp(1, 2)
        tcp(2, 1)
        run("ovs-vsctl", "del-port", "mlx5-sfs", reps[1])
        isolated = subprocess.run(["ip", "netns", "exec", "mlx5-sf1", "ping",
                                   "-c", "2", "-W", "1", "198.18.10.2"], capture_output=True)
        if isolated.returncode == 0:
            raise RuntimeError("SF packets bypassed OVS after representor removal")
        run("ovs-vsctl", "add-port", "mlx5-sfs", reps[1])
        ping(1, 2)
        for number in (1, 2):
            run("ovs-vsctl", "del-port", "mlx5-sfs", reps[number])
            remove(allocated[number], number)
            run("ip", "netns", "del", f"mlx5-sf{number}")
        if cycle == 0:
            allocated = {n: add_sf(device, n) for n in (1, 2)}
    run("ovs-vsctl", "del-br", "mlx5-sfs")
    run("devlink", "dev", "eswitch", "set", device, "mode", "legacy")
    print("MLX5_NATIVE_SF_OVS_FORWARDING_RECREATION_PASSED", flush=True)


if __name__ == "__main__":
    main()
