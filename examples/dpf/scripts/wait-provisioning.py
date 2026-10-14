#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Handle external reboot requests and wait for both real DPU Ready conditions."""
import json
from pathlib import Path
import subprocess
import time

KUBECTL = ["vm", "shell", "dpf-management", "--", "sudo", "kubectl",
           "--kubeconfig=/etc/kubernetes/admin.conf", "-n", "dpf-operator-system"]
ANNOTATION = "provisioning.dpu.nvidia.com/dpunode-external-reboot-required"


def main():
    script = Path(__file__).with_name("reset-host-redfish.py")
    subprocess.run(["vm", "cp", str(script), "dpf-management:/tmp/dpf-reset-host.py"], check=True)
    deadline = time.monotonic() + 1800
    while time.monotonic() < deadline:
        nodes = json.loads(subprocess.check_output(KUBECTL + ["get", "dpunodes", "-o", "json"]))
        for node in nodes["items"]:
            metadata = node["metadata"]
            if ANNOTATION not in metadata.get("annotations", {}):
                continue
            name = metadata["name"]
            if name not in ("worker1", "worker2"):
                raise RuntimeError(f"Unexpected reboot target: {name}")
            index = name[-1]
            command = ["vm", "shell", f"dpf-host-{index}", "--",
                       "cat", "/proc/sys/kernel/random/boot_id"]
            old_boot = subprocess.check_output(command, text=True).strip()
            if not old_boot:
                raise RuntimeError(f"{name}: host did not report a boot ID before reset")
            subprocess.run(["vm", "shell", "dpf-management", "--", "sudo", "python3",
                            "/tmp/dpf-reset-host.py", index], check=True)
            reboot_deadline = time.monotonic() + 300
            while time.monotonic() < reboot_deadline:
                result = subprocess.run(command, text=True, capture_output=True)
                if result.returncode == 0 and result.stdout.strip() and result.stdout.strip() != old_boot:
                    break
                if result.returncode:
                    print(f"Waiting for {name} SSH after reset: {result.stderr.strip()}", flush=True)
                time.sleep(5)
            else:
                raise RuntimeError(f"{name}: host boot ID did not change within five minutes")
            subprocess.run(KUBECTL + ["annotate", "dpunode", name, ANNOTATION + "-"], check=True)
            print(f"{name}: verified reboot and acknowledged request", flush=True)
        dpus = json.loads(subprocess.check_output(KUBECTL + ["get", "dpus", "-o", "json"]))["items"]
        if len(dpus) == 2 and all(any(c["type"] == "Ready" and c["status"] == "True"
                                     for c in d.get("status", {}).get("conditions", [])) for d in dpus):
            print("Both DPUs are Ready", flush=True)
            return
        print("DPU phases: " + ", ".join(d["metadata"]["name"] + "=" +
              d.get("status", {}).get("phase", "Pending") for d in dpus), flush=True)
        time.sleep(10)
    raise RuntimeError("DPUs did not become Ready within thirty minutes")


if __name__ == "__main__":
    main()
