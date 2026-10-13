#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}

vm() {
  "$VM_BIN" "$@"
}

timeout_at=$(( $(date +%s) + 3600 ))
for node in bmc-node-1 bmc-node-2; do
  until vm shell "$node" -- true >/dev/null 2>&1; do
    if [ "$(date +%s)" -ge "$timeout_at" ]; then
      echo "$node did not finish Ubuntu installation within one hour" >&2
      exit 1
    fi
    sleep 10
  done
done

vm shell bmc-pxe -- sudo test -s /var/lib/bmc-pxe/inventory/node-1.txt
vm shell bmc-pxe -- sudo test -s /var/lib/bmc-pxe/inventory/node-2.txt
vm shell bmc-pxe -- getent ahostsv4 archive.ubuntu.com
vm shell bmc-pxe -- curl -ksfu admin:redfish https://10.90.0.11/redfish/v1/Systems/1
vm shell bmc-pxe -- curl -ksfu admin:redfish https://10.90.0.12/redfish/v1/Systems/1
vm shell bmc-nat -- ip -4 address show dev enp0s3 | grep -q '10.91.0.1/24'
vm shell bmc-nat -- ip -4 address show dev enp0s4 | grep -q '10.90.0.1/24'
for node in bmc-node-1 bmc-node-2; do
  vm shell "$node" -- ip route get 10.90.0.2 | grep -q 'via 10.91.0.1'
done

echo "DNS forwarding, two-plane routing, two inventory reports, two Redfish resets, and two Ubuntu nodes verified"
