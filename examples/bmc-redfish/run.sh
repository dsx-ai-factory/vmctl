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

wait_for_guest() {
  machine=$1
  shift
  until vm shell "$machine" -- "$@" >/dev/null 2>&1; do
    sleep 2
  done
}

vm stack up --build -f "$example_dir/vm.yaml" &&
  wait_for_guest bmc-pxe systemctl is-active --quiet bmc-pxe.service &&
  wait_for_guest bmc-pxe systemctl is-active --quiet dnsmasq.service &&
  wait_for_guest bmc-pxe curl -ksfu admin:redfish https://10.90.0.11/redfish/v1/Systems/1 &&
  wait_for_guest bmc-pxe curl -ksfu admin:redfish https://10.90.0.12/redfish/v1/Systems/1 &&
  VM_BIN="$VM_BIN" "$example_dir/verify.sh"
