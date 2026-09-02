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

export_network() {
  network=$1
  bridge=$2
  result=$(sudo_vm network export --format json "$network")
  host_interface=$(printf '%s' "$result" | jq -er .host_interface)
  if ! ip link show "$bridge" >/dev/null 2>&1; then
    sudo ip link add name "$bridge" type bridge
  fi
  sudo ip link set dev "$bridge" up
  sudo ip link set dev "$host_interface" master "$bridge"
  printf '%s -> %s -> %s\n' "$network" "$host_interface" "$bridge"
}

export_network rms-local-bmc rms-vm-bmc
export_network rms-local-nvos rms-vm-nvos
