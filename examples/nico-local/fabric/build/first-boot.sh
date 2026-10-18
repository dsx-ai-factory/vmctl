#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -eu
# A failed reconfiguration must not leave a stale readiness marker.
rm -f /run/nico-fabric-ready
# Fixed switch capacity is independent of the connected DPU inventory.
for link in $(seq 1 16); do
 for suffix in '' b; do
  offset=0
  [ "$suffix" != b ] || offset=16
  mac=$(printf '52:54:00:30:00:%02x' "$((link + offset))")
  /usr/local/libexec/vm-tor-configure-port "dpu$link$suffix" "$mac" 9216
 done
done
/usr/local/libexec/vm-tor-configure-port cp-uplink 52:54:00:30:00:fe 1500
ip address replace 10.120.0.1/32 dev lo
systemctl restart systemd-networkd
# Install egress NAT before restarting FRR and declaring the fabric ready.
/usr/local/libexec/nico-local-cluster-nat
# Configure every switch port, including ports with no connected DPU.
config=$(mktemp)
trap 'rm -f -- "$config"' EXIT
awk -v count=16 -f /usr/local/libexec/nico-local-fabric-peers.awk \
  /etc/frr/frr.conf >"$config"
install -o frr -g frr -m 0640 "$config" /etc/frr/frr.conf
# FRR can start with only the valid subset of a configuration. Reject unknown
# commands before declaring the fabric ready, at build time and on every boot.
vtysh -C -f /etc/frr/frr.conf
systemctl restart frr
touch /run/nico-fabric-ready
