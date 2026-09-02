#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

VM_BIN=${VM_BIN:-vm}

sudo_vm() {
  if [ -n "${VM_STATE_DIR:-}" ]; then
    sudo "$VM_BIN" --state-dir "$VM_STATE_DIR" "$@"
  else
    sudo "$VM_BIN" "$@"
  fi
}

unexport_network() {
  network=$1
  bridge=$2
  if ! result=$("$VM_BIN" network inspect --format json "$network" 2>/dev/null); then
    if ip link show "$bridge" >/dev/null 2>&1; then
      sudo ip link delete dev "$bridge" type bridge
    fi
    return 0
  fi
  host_interface=$(printf '%s' "$result" | jq -r '.host_interface // empty')
  if [ -n "$host_interface" ] && ip link show "$host_interface" >/dev/null 2>&1; then
    sudo ip link set dev "$host_interface" nomaster
  fi
  sudo_vm network unexport "$network" >/dev/null
  if ip link show "$bridge" >/dev/null 2>&1; then
    sudo ip link delete dev "$bridge" type bridge
  fi
}

unexport_network rms-local-bmc rms-vm-bmc
unexport_network rms-local-nvos rms-vm-nvos
echo "withdrew the RMS local VM network exports"
