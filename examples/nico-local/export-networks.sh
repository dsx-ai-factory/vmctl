#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

export_network() {
  network=$1
  bridge=$2
  result=$(sudo "$VM_BIN" --state-dir "$STATE_DIR" network export --format json "$network")
  host_interface=$(printf '%s' "$result" | jq -er .host_interface)
  if ! ip link show "$bridge" >/dev/null 2>&1; then
    sudo ip link add name "$bridge" type bridge
  fi
  sudo ip link set dev "$bridge" up
  sudo ip link set dev "$host_interface" master "$bridge"
  printf '%s -> %s -> %s\n' "$network" "$host_interface" "$bridge"
}

export_network bmc-admin nico-vm-admin
export_network fabric nico-vm-fabric
export_network host-link-1 nico-vm-host-1
export_network host-link-2 nico-vm-host-2
export_network host-link-3 nico-vm-host-3
