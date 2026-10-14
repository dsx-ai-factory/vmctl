#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Disable GRO in DPU and pod network namespaces, including recreated links."""
import json
import subprocess
import sys


def output(args):
    return subprocess.check_output(args, text=True, stderr=subprocess.PIPE)


def reconcile():
    namespaces = json.loads(output([
        "lsns", "--type", "net", "--json", "--output", "NS,PID"
    ]))["namespaces"]
    changed = 0
    for namespace in namespaces:
        prefix = ["nsenter", "--target", str(namespace["pid"]), "--net", "--"]
        links = json.loads(output(prefix + ["ip", "-j", "link", "show"]))
        for link in links:
            name = link["ifname"]
            if name == "lo":
                continue
            command = prefix + ["ethtool"]
            features = output(command + ["-k", name])
            status = next((line.split()[1] for line in features.splitlines()
                           if line.startswith("generic-receive-offload:")), None)
            if status == "off":
                continue
            if status != "on":
                raise RuntimeError(f"GRO status unavailable for {name}")
            output(command + ["-K", name, "gro", "off"])
            if "generic-receive-offload: off" not in output(command + ["-k", name]):
                raise RuntimeError(f"GRO remains enabled on {name}")
            changed += 1
    return changed


if __name__ == "__main__":
    try:
        changed = reconcile()
    except (OSError, subprocess.CalledProcessError, ValueError, KeyError, RuntimeError) as error:
        # Namespace/link removal can race this pass. Report the failed pass;
        # systemd's timer starts a fresh discovery on the next interval.
        print(f"Cannot disable DPU GRO: {error}", file=sys.stderr)
        sys.exit(1)
    if changed:
        print(f"Disabled GRO on {changed} DPU interfaces")
