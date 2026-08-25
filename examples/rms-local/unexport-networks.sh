#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

unexport_network() {
  network=$1
  bridge=$2
  if ! result=$("$VM_BIN" --state-dir "$STATE_DIR" network inspect --format json "$network" 2>/dev/null); then
    if ip link show "$bridge" >/dev/null 2>&1; then
      sudo ip link delete dev "$bridge" type bridge
    fi
    return 0
  fi
  host_interface=$(printf '%s' "$result" | jq -r '.host_interface // empty')
  if [ -n "$host_interface" ] && ip link show "$host_interface" >/dev/null 2>&1; then
    sudo ip link set dev "$host_interface" nomaster
  fi
  sudo "$VM_BIN" --state-dir "$STATE_DIR" network unexport "$network" >/dev/null
  if ip link show "$bridge" >/dev/null 2>&1; then
    sudo ip link delete dev "$bridge" type bridge
  fi
}

unexport_network rms-local-bmc rms-vm-bmc
unexport_network rms-local-nvos rms-vm-nvos
echo "withdrew the RMS local VM network exports"
