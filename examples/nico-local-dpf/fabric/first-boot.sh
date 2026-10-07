#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -eu
# A failed reconfiguration must not leave a stale readiness marker.
rm -f /run/nico-fabric-ready
sys_class_net=${NICO_FABRIC_SYS_CLASS_NET:-/sys/class/net}
host_count=${NICO_LOCAL_HOST_COUNT:-2}
case "$host_count" in
  [2-8]) ;;
  *) echo 'NICO_LOCAL_HOST_COUNT must be an integer from 2 through 8' >&2; exit 2 ;;
esac
# MAC-based names work on both host architectures and survive PCI slot changes.
for link in $(seq 1 "$host_count"); do
 for suffix in '' b; do
  number=$link$suffix
  offset=0
  [ "$suffix" != b ] || offset=16
  mac=$(printf '52:54:00:30:00:%02x' "$((link + offset))")
  interface=
  for entry in "$sys_class_net"/*; do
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
done
# The service-facing link is mandatory and uses the control-plane MTU.
mac=52:54:00:30:00:fe
interface=
for entry in "$sys_class_net"/*; do
  [ "$(cat "$entry/address")" = "$mac" ] || continue
  interface=${entry##*/}
  break
done
[ -n "$interface" ] || {
  printf '%s\n' 'fabric control-plane uplink is missing' \
    "  expected MAC: $mac" \
    '  expected network: nico-local-dpf-fabric' \
    '  hint: attach the required control-plane uplink to the ToR' >&2
  exit 1
}
if [ "$interface" != cp-uplink ]; then
  ip link set dev "$interface" down
  ip link set dev "$interface" name cp-uplink
fi
ip link set dev cp-uplink mtu 1500 up
ip address replace 10.120.0.1/32 dev lo
systemctl restart systemd-networkd
# Install egress NAT before restarting FRR and declaring the fabric ready.
/usr/local/libexec/nico-local-cluster-nat
# Only lab wiring is count-dependent; retain the image's native BGP policies.
config=$(mktemp)
trap 'rm -f -- "$config"' EXIT
awk -v count="$host_count" -f /usr/local/libexec/nico-local-fabric-peers.awk \
  /etc/frr/frr.conf >"$config"
install -o frr -g frr -m 0640 "$config" /etc/frr/frr.conf
# FRR can start with only the valid subset of a configuration. Reject unknown
# commands before declaring the fabric ready, at build time and on every boot.
vtysh -C -f /etc/frr/frr.conf
systemctl restart frr
touch /run/nico-fabric-ready
