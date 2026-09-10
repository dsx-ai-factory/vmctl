#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -eu
# MAC-based names work on both host architectures and survive PCI slot changes.
for link in 1:01 2:02 3:03 1b:11 2b:12 3b:13; do
  number=${link%:*}
  mac="52:54:00:30:00:${link#*:}"
  interface=
  for entry in /sys/class/net/*; do
    [ "$(cat "$entry/address")" = "$mac" ] || continue
    interface=${entry##*/}
    break
  done
  [ -n "$interface" ] || {
    echo "fabric DPU $number link is missing (expected MAC $mac)" >&2
    exit 1
  }
  if [ "$interface" != "dpu$number" ]; then
    ip link set dev "$interface" down
    ip link set dev "$interface" name "dpu$number"
  fi
  ip link set dev "dpu$number" mtu 9216 up
done
systemctl restart systemd-networkd
# FRR can start with only the valid subset of a configuration. Reject unknown
# commands before declaring the fabric ready, at build time and on every boot.
vtysh -C -f /etc/frr/frr.conf
systemctl restart frr
touch /run/nico-fabric-ready
