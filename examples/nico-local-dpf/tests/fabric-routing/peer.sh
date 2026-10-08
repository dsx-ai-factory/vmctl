#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ $EUID == 0 && ${1:-} =~ ^[12]$ ]] || exit 2
number=$1
for offset in 0 16; do
  mac=$(printf '52:54:00:40:00:%02x' "$((number + offset))")
  interface=
  for entry in /sys/class/net/*; do
    [[ $(cat "$entry/address") == "$mac" ]] || continue
    interface=${entry##*/}
    break
  done
  [[ -n $interface ]] || { echo "Missing peer link: $mac" >&2; exit 1; }
  ip link set dev "$interface" down
  if [[ "$interface" != "peer$offset" ]]; then
    ip link set dev "$interface" name "peer$offset"
  fi
  ip link set dev "peer$offset" mtu 9216 up
done
cat >/etc/systemd/network/05-nico-fabric-test.network <<'EOF'
[Match]
Name=peer*
[Network]
DHCP=no
LinkLocalAddressing=ipv6
IPv6AcceptRA=no
KeepConfiguration=yes
EOF
systemctl restart systemd-networkd
ip address replace "10.120.254.$number/32" dev lo
cat >/etc/frr/frr.conf <<EOF
frr defaults datacenter
hostname fabric-test-peer$number
service integrated-vtysh-config
router bgp $((65100 + number))
 bgp router-id 10.120.254.$number
 no bgp ebgp-requires-policy
 neighbor TOR peer-group
 neighbor TOR remote-as external
 neighbor peer0 interface peer-group TOR
 neighbor peer16 interface peer-group TOR
 address-family ipv4 unicast
  network 10.120.254.$number/32
  neighbor TOR activate
 exit-address-family
 address-family l2vpn evpn
  neighbor TOR activate
 exit-address-family
EOF
chown frr:frr /etc/frr/frr.conf
chmod 0640 /etc/frr/frr.conf
vtysh -C -f /etc/frr/frr.conf
systemctl restart frr
