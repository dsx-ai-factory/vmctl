#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Run in management: wait for DPU shutdown, then reset its paired host BMC."""
import base64
import json
import ssl
import subprocess
import sys
import time
import urllib.request


def request(base, password, path, data=None, method=None):
    # These isolated example BMCs use deployment-local, self-signed certificates.
    context = ssl._create_unverified_context()
    headers = {"Authorization": "Basic " + base64.b64encode(
        ("root:" + password).encode()).decode(), "Content-Type": "application/json"}
    req = urllib.request.Request(base + path, headers=headers,
                                 data=None if data is None else json.dumps(data).encode(), method=method)
    with urllib.request.urlopen(req, context=context, timeout=30) as response:
        body = response.read()
        return json.loads(body) if body else {}


def main():
    if len(sys.argv) != 2 or sys.argv[1] not in ("1", "2"):
        raise SystemExit("Expected host index 1 or 2")
    index = int(sys.argv[1])
    secret = json.loads(subprocess.check_output([
        "kubectl", "--kubeconfig=/etc/kubernetes/admin.conf", "-n", "dpf-operator-system",
        "get", "secret", "bmc-shared-password", "-o", "json"]))
    password = base64.b64decode(secret["data"]["password"]).decode()
    dpu = f"https://192.168.50.250:{18442 + index}"
    deadline = time.monotonic() + 300
    while request(dpu, password, "/redfish/v1/Systems/Bluefield")["PowerState"] != "Off":
        if time.monotonic() >= deadline:
            raise RuntimeError(f"DPU {index} did not power off before host reset")
        time.sleep(5)
    host = f"https://192.168.50.{50 + index}"
    # Public factory credential of the repository's isolated Host BMC image.
    factory_password = "0penBmc"
    members = request(host, factory_password, "/redfish/v1/Systems")["Members"]
    if len(members) != 1:
        raise RuntimeError(f"Host BMC {index}: expected exactly one system")
    system = request(host, factory_password, members[0]["@odata.id"])
    request(host, factory_password, members[0]["@odata.id"],
            {"Boot": {"BootSourceOverrideTarget": "Hdd", "BootSourceOverrideEnabled": "Continuous"}},
            method="PATCH")
    request(host, factory_password, system["Actions"]["#ComputerSystem.Reset"]["target"],
            {"ResetType": "ForceRestart"})
    print(f"Host {index}: Redfish reset submitted after DPU power-off")


if __name__ == "__main__":
    main()
