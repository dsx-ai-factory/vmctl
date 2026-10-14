#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Create a deployment-owned BMC password without logging credential material."""
import json
import secrets
import subprocess


def main():
    kubectl = ["kubectl", "--kubeconfig=/etc/kubernetes/admin.conf",
               "-n", "dpf-operator-system"]
    existing = subprocess.check_output(kubectl + [
        "get", "secret", "bmc-shared-password", "--ignore-not-found", "-o", "name"],
        text=True)
    if existing.strip():
        return
    resource = {
        "apiVersion": "v1", "kind": "Secret",
        "metadata": {"name": "bmc-shared-password", "namespace": "dpf-operator-system"},
        "type": "Opaque",
        "stringData": {"password": "Dpf!" + secrets.token_hex(12)},
    }
    subprocess.run(kubectl + ["create", "-f", "-"],
                   input=json.dumps(resource), text=True, check=True)


if __name__ == "__main__":
    main()
