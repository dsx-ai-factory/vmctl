#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Sourced only inside the disposable HBN guest. These bridges model physical
# wires from SF representors to VM NICs; they contain no L3 or tenant state.
fabric_ports() {
  local side number mac interface bridge entry
  install -m 0644 "$payload/fabric-link.network" \
    /etc/systemd/network/05-hbn-fidelity-uplink.network
  networkctl reload
  for side in left right; do
    if [[ $side == left ]]; then number=1; else number=2; fi
    mac="52:54:00:40:00:0$number"
    interface=
    for entry in /sys/class/net/*; do
      [[ $(<"$entry/address") == "$mac" ]] || continue
      interface=${entry##*/}
      break
    done
    [[ -n $interface ]] || { echo "missing owned fabric NIC: $mac" >&2; return 1; }
    networkctl reconfigure "$interface"
    ip address flush dev "$interface"
    sysctl -w "net.ipv6.conf.$interface.disable_ipv6=1"
    bridge="wire-$side"
    ip link add "$bridge" type bridge
    sysctl -w "net.ipv6.conf.$bridge.disable_ipv6=1"
    ip link set "$interface" mtu 9000 master "$bridge" up
    ip link add "sf-$side" type veth peer name "rep-$side"
    ip link set "rep-$side" mtu 9000 master "$bridge" up
    sysctl -w "net.ipv6.conf.rep-$side.disable_ipv6=1"
    ip link set "$bridge" mtu 9000 up
  done
}
