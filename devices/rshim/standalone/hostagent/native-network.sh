#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -eu
export LC_ALL=C

fail() {
  echo "rshim-platform-network: $*" >&2
  exit 1
}

prepare_steering() {
  device=pci/$pci
  if ! status=$(devlink dev eswitch show "$device"); then
    fail "cannot query eswitch mode for $device"
  fi
  eswitch_mode=$(printf '%s\n' "$status" | awk '{ for (i=1; i<NF; i++) if ($i == "mode") print $(i+1) }')
  case "$eswitch_mode" in
    legacy)
      # The model supports kernel DMFS plus independent userspace HWS.
      # Select DMFS before switchdev; the driver forbids changing it afterward.
      if ! devlink dev param set "$device" name flow_steering_mode value dmfs cmode runtime; then
        fail "cannot select dmfs for $device before switchdev"
      fi
      ;;
    switchdev) ;;
    *) fail "unexpected eswitch mode '$eswitch_mode' for $device" ;;
  esac
  if ! status=$(devlink dev param show "$device" name flow_steering_mode); then
    fail "cannot query flow_steering_mode for $device"
  fi
  steering_mode=$(printf '%s\n' "$status" | awk '$1 == "cmode" && $2 == "runtime" && $3 == "value" { print $4 }')
  if [ "$steering_mode" != dmfs ]; then
    fail "$device requires runtime flow_steering_mode=dmfs; found '$steering_mode' in $eswitch_mode mode (select dmfs while in legacy mode before restarting this service)"
  fi
}

rename_link() {
  current=$1 target=$2
  if [ "$current" != "$target" ]; then
    ip link set dev "$current" down
    ip link set dev "$current" name "$target"
  fi
  ip link set dev "$target" up
}

# Sourcing exposes the steering operation to the command-level regression.
if [ "${RSHIM_NETWORK_SOURCE_ONLY:-0}" = 1 ]; then
  return
fi

# Both PFs are required; missing hardware is a provisioning failure.
test -d /sys/bus/pci/devices/0000:03:00.0/net
modprobe --ignore-install mlx5_ib
for port in 0 1; do
  pci=0000:03:00.$port
  test "$(basename "$(readlink -f /sys/bus/pci/devices/$pci/driver)")" = mlx5_core
  prepare_steering
  uplink=
  for path in /sys/bus/pci/devices/$pci/net/*; do
    [ -e "$path" ] || continue
    # Both emulated PFs currently report physical port 0. Representors have
    # different phys_port_name values and must never inherit uplink names.
    if [ "$(cat "$path/phys_port_name")" = p0 ]; then
      test -z "$uplink"
      uplink=$(basename "$path")
    fi
  done
  test -n "$uplink"
  rename_link "$uplink" p$port
  if [ "$eswitch_mode" = legacy ]; then
    devlink dev eswitch set pci/$pci mode switchdev
  fi
done
