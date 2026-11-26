#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
"""Run an authenticated native OpenBMC power cycle against two offline fixtures."""
import argparse
import json
from pathlib import Path
import secrets
import subprocess
import tempfile
import time

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--vm", default="vm")
parser.add_argument("--state-dir", required=True)
parser.add_argument("--image", default="library/openbmc-arm64:dev")
args = parser.parse_args()
vm = [args.vm, "--state-dir", args.state_dir]
prefix = "openbmc-test-" + secrets.token_hex(4)
password = secrets.token_urlsafe(24)


def call(command, **kwargs):
    return subprocess.run(command, text=True, capture_output=True, check=True,
                          timeout=kwargs.pop("timeout", 90), **kwargs).stdout.strip()


def state(role):
    return json.loads(call(vm + ["inspect", prefix + "-" + role]))["state"]


def until(check, name, timeout=180):
    end = time.monotonic() + timeout
    while True:
        try:
            if check():
                return
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired):
            pass
        if time.monotonic() >= end:
            raise RuntimeError("Timed out waiting for " + name)
        time.sleep(2)


def http(path, payload=None):
    # Curl reads credentials from stdin in the guest. Each VM has zero NICs.
    command = vm + ["shell", prefix + "-bmc", "--", "curl", "--config", "-",
                    "-kfsS", "--max-time", "20", "https://127.0.0.1" + path]
    if payload:
        command += ["-H", "Content-Type: application/json", "-d", json.dumps(payload)]
    return call(command, input='user = "root:' + password + '"\n')


with tempfile.TemporaryDirectory(prefix="openbmc-standalone-") as temp:
    stack_file = Path(temp) / "vm.yaml"
    password_hash = call(["openssl", "passwd", "-6", "-stdin"], input=password + "\n")
    roles = {}
    for role in ("target", "control", "bmc", "unbound"):
        roles[prefix + "-" + role] = {
            "image": args.image if role in ("bmc", "unbound") else "library/ubuntu-26.04-arm64:latest",
            "arch": "aarch64", "accelerator": "kvm", "cpu_model": "host",
            "firmware": "/usr/share/qemu-efi-aarch64/QEMU_EFI.fd", "cpus": 1,
            "memory_mib": 1024, "nics": [], "allow_egress": False, "wait_ready": False,
        }
    roles[prefix + "-bmc"]["power_target"] = prefix + "-target"
    for role in ("bmc", "unbound"):
        roles[prefix + "-" + role]["env"] = {"BMC_ROOT_PASSWORD_HASH": {"value": password_hash}}
    stack_file.write_text(json.dumps({"version": "0.6", "name": prefix, "vms": roles}))
    stack = vm + ["stack", "-f", str(stack_file)]
    call(stack + ["validate"])
    try:
        call(stack + ["up"], timeout=600)
        until(lambda: bool(json.loads(http("/redfish/v1/Systems"))["Members"]), "Redfish")
        def unbound_refused():
            command = ('test "$(systemctl show vmctl-power -p ExecMainStatus --value)" = 1 '
                       "&& ! systemctl is-active --quiet bmcweb")
            call(vm + ["shell", prefix + "-unbound", "--", "sh", "-ec", command])
            return True

        # bmcweb asks the mapper for children relative to the inventory root.
        inventory = call(vm + ["shell", prefix + "-bmc", "--", "busctl", "call",
                               "xyz.openbmc_project.ObjectMapper", "/xyz/openbmc_project/object_mapper",
                               "xyz.openbmc_project.ObjectMapper", "GetSubTreePaths", "sias",
                               "/xyz/openbmc_project/inventory", "0", "1",
                               "xyz.openbmc_project.Inventory.Item.System"])
        assert '"/xyz/openbmc_project/inventory/system"' in inventory, inventory
        until(unbound_refused, "unbound startup refusal")
        print("PASS unbound BMC refused target control", flush=True)
        system = json.loads(http("/redfish/v1/Systems"))["Members"][0]["@odata.id"]
        for action, expected in (("ForceOff", "stopped"), ("On", "running")):
            http(system + "/Actions/ComputerSystem.Reset", {"ResetType": action})
            until(lambda: state("target") == expected, "target " + expected)
            assert state("control") == "running"
            observed = json.loads(http(system))["PowerState"]
            assert observed == ("Off" if expected == "stopped" else "On"), observed
            print(f"PASS {action}: target={expected}, control=running", flush=True)
    finally:
        call(stack + ["down", "--force"], timeout=600)
