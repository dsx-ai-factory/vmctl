#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Exercise the actual fabric image with two stock-FRR peers and dual uplinks."""
import argparse
import json
import os
from pathlib import Path
import platform
import shutil
import signal
import subprocess
import sys
import tempfile
import time


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--fabric-image", default="nico-local-dpf/fabric:latest")
    parser.add_argument("--peer-image", help="defaults to the native library/tor image")
    parser.add_argument("--output-dir", type=Path)
    args = parser.parse_args()
    arch = platform.machine()
    if arch not in ("aarch64", "x86_64") or not os.access("/dev/kvm", os.R_OK | os.W_OK):
        raise RuntimeError("A native ARM64 or AMD64 host with accessible KVM is required")
    vm = shutil.which("vm")
    if vm is None:
        raise RuntimeError("The installed vm client must be in PATH")
    peer_image = args.peer_image or f"library/tor-{'arm64' if arch == 'aarch64' else 'amd64'}:latest"
    work = (args.output_dir or Path(tempfile.mkdtemp(prefix="nico-fabric-routing-"))).resolve()
    work.mkdir(parents=True, exist_ok=True)
    if any(work.iterdir()):
        raise RuntimeError(f"Artifact directory must be empty: {work}")
    print(f"Artifacts: {work}", flush=True)
    fixture = Path(__file__).resolve().parent
    name = "nico-fabric-test-" + os.urandom(5).hex()
    stack = work / "vm.yaml"
    template = (fixture / "vm.yaml").read_text()
    for key, value in {"FABRIC_TEST_NAME": name, "FABRIC_TEST_PEER_IMAGE": peer_image,
                       "FABRIC_TEST_IMAGE": args.fabric_image, "FABRIC_TEST_ARCH": arch}.items():
        template = template.replace(key, value)
    if arch == "aarch64":
        template = template.replace("    arch: aarch64\n", "    arch: aarch64\n    firmware: /usr/share/AAVMF/AAVMF_CODE.fd\n")
    stack.write_text(template)

    def command(label, argv, *, input_text=None, timeout=120, check=True):
        try:
            result = subprocess.run(argv, input=input_text, text=True, capture_output=True,
                                    timeout=timeout, stdin=None if input_text is not None else subprocess.DEVNULL)
        except subprocess.TimeoutExpired as error:
            (work / f"{label}.log").write_bytes((error.stdout or b"") + (error.stderr or b""))
            raise RuntimeError(f"Timed out: {label}; see {work / (label + '.log')}") from error
        (work / f"{label}.log").write_text(result.stdout + result.stderr)
        if check and result.returncode:
            raise RuntimeError(f"Failed: {label} (exit {result.returncode}); see {work / (label + '.log')}")
        return result

    def guest(machine, label, script, *, check=True):
        return command(label, [vm, "shell", f"{name}-{machine}", "--", "sudo", "bash", "-s"],
                       input_text="set -euo pipefail\nexport LC_ALL=C\n" + script, check=check)

    # Acquire cleanup ownership only after checking for existing resources.
    machines = json.loads(command("vms-before", [vm, "ps", "--format", "json"]).stdout)["machines"]
    if any(m["name"].startswith(name) for m in machines):
        raise RuntimeError(f"VM name collision: {name}")
    networks = command("networks-before", [vm, "network", "list"]).stdout
    if name in networks:
        raise RuntimeError(f"Network name collision: {name}")
    command("validate", [vm, "stack", "-f", str(stack), "validate"])
    def terminate(signum, _frame):
        raise SystemExit(128 + signum)

    signal.signal(signal.SIGTERM, terminate)
    success = False
    try:
        command("up", [vm, "stack", "-f", str(stack), "up"], timeout=900)
        peer_script = (fixture / "peer.sh").read_text()
        for n in (1, 2):
            guest(f"peer{n}", f"setup-peer{n}", f"set -- {n}\n" + peer_script)
        deadline = time.monotonic() + 120
        while True:
            summary = json.loads(guest("tor", "bgp-convergence", "vtysh -c 'show bgp summary json'").stdout)
            if all(summary.get(af, {}).get("peers", {}).get(p, {}).get("state") == "Established"
                   for af in ("ipv4Unicast", "l2VpnEvpn") for p in ("dpu1", "dpu1b", "dpu16", "dpu16b")):
                routes = json.loads(guest("tor", "route-convergence", "ip -j -4 route show proto bgp").stdout)
                if {"10.120.254.1", "10.120.254.2"} <= {r["dst"].removesuffix("/32") for r in routes}:
                    break
            if time.monotonic() >= deadline:
                raise RuntimeError("Fabric BGP did not converge within 120 seconds")
            time.sleep(2)
        original_pids = guest("tor", "routing-pids", "pgrep -x zebra; pgrep -x bgpd").stdout

        def verify(stage):
            routes = json.loads(guest("tor", stage + "-routes", "ip -j -4 route show proto bgp").stdout)
            prefixes = {route["dst"].removesuffix("/32") for route in routes}
            if not {"10.120.254.1", "10.120.254.2"} <= prefixes:
                raise RuntimeError(f"{stage}: fabric lost BGP routes in the kernel: {sorted(prefixes)}")
            for n in (1, 2):
                guest(f"peer{n}", stage + f"-ping{n}",
                      f"ping -I 10.120.254.{n} -M do -s 1472 -c 3 -W 2 10.120.254.{3-n}")
            if guest("tor", stage + "-routing-pids", "pgrep -x zebra; pgrep -x bgpd").stdout != original_pids:
                raise RuntimeError(f"{stage}: FRR unexpectedly restarted")
            print(f"PASS: {stage}: learned kernel routes and bidirectional 1500-byte traffic; FRR unchanged", flush=True)

        ports = json.loads(guest("tor", "switch-ports", "ip -j link show").stdout)
        names = {port["ifname"] for port in ports}
        expected = {f"dpu{n}{suffix}" for n in range(1, 17) for suffix in ("", "b")}
        if not expected <= names:
            raise RuntimeError(f"Missing switch ports: {sorted(expected - names)}")
        boot_id = guest("tor", "switch-boot-id", "cat /proc/sys/kernel/random/boot_id").stdout
        # Remove the peer on the last pair of ports, then return it. The switch
        # must withdraw and relearn routes without a reboot or FRR restart.
        command("remove-peer", [vm, "stop", f"{name}-peer2"])
        deadline = time.monotonic() + 90
        while True:
            routes = json.loads(guest("tor", "withdrawal", "ip -j -4 route show proto bgp").stdout)
            if "10.120.254.2" not in {r["dst"].removesuffix("/32") for r in routes}:
                break
            if time.monotonic() >= deadline:
                raise RuntimeError("Removed peer's route did not withdraw")
            time.sleep(2)
        command("return-peer", [vm, "start", f"{name}-peer2"], timeout=300)
        deadline = time.monotonic() + 120
        while True:
            ready = guest("peer2", "return-peer-ready", "true", check=False)
            if ready.returncode == 0:
                break
            if time.monotonic() >= deadline:
                raise RuntimeError("Returned peer did not become reachable")
            time.sleep(2)
        guest("peer2", "return-peer-setup", "set -- 2\n" + peer_script)
        deadline = time.monotonic() + 120
        while True:
            routes = json.loads(guest("tor", "return-routes", "ip -j -4 route show proto bgp").stdout)
            if {"10.120.254.1", "10.120.254.2"} <= {r["dst"].removesuffix("/32") for r in routes}:
                break
            if time.monotonic() >= deadline:
                raise RuntimeError("Returned peer's route did not converge")
            time.sleep(2)
        if guest("tor", "switch-boot-id-after", "cat /proc/sys/kernel/random/boot_id").stdout != boot_id:
            raise RuntimeError("Switch rebooted during peer removal/return")
        verify("peer-return")
        print("PASS: 32 switch ports; last-port peer removed and returned without switch restart", flush=True)

        verify("initial")
        guest("tor", "networkd-reconfigure", "networkctl reconfigure dpu1 dpu1b dpu16 dpu16b; sleep 3")
        verify("after-reconfigure")
        guest("tor", "networkd-restart", "systemctl restart systemd-networkd; sleep 3")
        verify("after-restart")
        # Reach the ToR's user-network gateway from routed peer loopbacks. A
        # host route overrides each peer's own connected management subnet.
        gateway = json.loads(guest("tor", "nat-default",
                                  "ip -j -4 route show default").stdout)[0]['gateway']
        for n in (1, 2):
            guest(f"peer{n}", f"nat-egress-{n}",
                  # FRR prefers the peer's own DHCP route (distance zero).
                  "ip route del default proto dhcp\n"
                  "for attempt in $(seq 1 30); do\n"
                  "  route=$(ip -4 route show default proto bgp)\n"
                  "  [ -z \"$route\" ] || break\n"
                  "  sleep 1\n"
                  "done\n"
                  "test -n \"$route\"\n"
                  "nhid=$(ip -j -4 route show default proto bgp | "
                  "python3 -c 'import json,sys; print(json.load(sys.stdin)[0][\"nhid\"])')\n"
                  f"ip route replace {gateway}/32 nhid \"$nhid\"\n"
                  f"ping -I 10.120.254.{n} -c 3 -W 2 {gateway}\n")
        nat = json.loads(guest("tor", "nat-counters",
                              "nft -j list table ip nico_cluster_nat").stdout)
        counters = [expr['counter']['packets'] for item in nat['nftables']
                    for expr in item.get('rule', {}).get('expr', []) if 'counter' in expr]
        if not counters or sum(counters) < 2:
            raise RuntimeError('Peer egress did not traverse cluster NAT')
        guest("tor", "nat-reapply", "/usr/local/libexec/nico-local-cluster-nat")
        guest("peer1", "nat-after-reapply", f"ping -I 10.120.254.1 -c 3 -W 2 {gateway}")
        print('PASS: both peers use ToR default routing and NAT; reapplication succeeds', flush=True)
        # The generic e* rule must not match these ports through their enx aliases.
        status = guest("tor", "network-selection", "networkctl --no-pager --lines=0 status dpu1 dpu1b dpu16 dpu16b").stdout
        network_files = [line.split(":", 1)[1].strip() for line in status.splitlines()
                         if line.strip().startswith("Network File:")]
        if network_files != ["/etc/systemd/network/05-nico-fabric.network"] * 4:
            raise RuntimeError("Fabric ports did not all select their dedicated network configuration")
        cp_status = guest("tor", "cp-network-selection",
                          "networkctl --no-pager --lines=0 status cp-uplink").stdout
        if "Network File: /etc/systemd/network/05-nico-cp-uplink.network" not in cp_status:
            raise RuntimeError("Control-plane uplink did not select its dedicated network configuration")
        success = True
    finally:
        try:
            diagnostic = guest("tor", "failure-state", "ip -d link; ip -4 route; ip nexthop; "
                               "vtysh -c 'show ip route'; networkctl --no-pager status dpu1 dpu1b dpu16 dpu16b; "
                               "journalctl -u systemd-networkd -u frr --no-pager -n 300", check=False)
            if diagnostic.returncode:
                print("warning: fabric diagnostic capture failed; see failure-state.log", flush=True)
        except RuntimeError as error:
            print(f"warning: {error}", flush=True)
        command("down", [vm, "stack", "-f", str(stack), "down", "--force"], timeout=300)
        final = json.loads(command("vms-after", [vm, "ps", "--format", "json"]).stdout)["machines"]
        if any(m["name"].startswith(name) for m in final):
            raise RuntimeError(f"Test VMs remain after cleanup: {name}")
        (work / "result.json").write_text(json.dumps({"passed": success, "cleanup": "passed",
                                                    "fabric_image": args.fabric_image,
                                                    "peer_image": peer_image}, indent=2) + "\n")
        print("Removed the three test VMs and their stack resources.", flush=True)


if __name__ == "__main__":
    try:
        main()
    except RuntimeError as error:
        print(f"Fabric routing regression failed: {error}", file=sys.stderr)
        sys.exit(1)
