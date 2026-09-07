#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

state_dir=/var/lib/nico-local/dpf-compatibility
admin_interface=nico-vm-admin
control_plane_link_local=fe80::ff:fe00:1
redfish_chain=NICO_LOCAL_DPF_REDFISH

for _attempt in $(seq 1 90); do
  if ip link show dev "$admin_interface" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done
ip link show dev "$admin_interface" >/dev/null 2>&1 || {
  echo "NICo DPF compatibility bridge is unavailable: $admin_interface" >&2
  exit 1
}

install -d -m 0700 "$state_dir"
ip address replace 192.168.50.250/24 dev "$admin_interface"
ip -6 address replace "$control_plane_link_local/64" dev "$admin_interface"

create_certificate() {
  name=$1
  address=$2
  certificate=$state_dir/$name.crt
  key=$state_dir/$name.key
  if [ ! -s "$certificate" ] || [ ! -s "$key" ]; then
    openssl req -x509 -newkey rsa:2048 -nodes -days 3650 \
      -subj "/CN=$name" -addext "subjectAltName=IP:$address" \
      -keyout "$key" -out "$certificate" >/dev/null 2>&1
    chmod 0600 "$key"
    chmod 0644 "$certificate"
  fi
}

create_certificate registry 192.168.49.250
create_certificate redfish 192.168.50.250

if ! iptables -w -t nat -S "$redfish_chain" >/dev/null 2>&1; then
  iptables -w -t nat -N "$redfish_chain"
fi
iptables -w -t nat -F "$redfish_chain"
if ! iptables -w -t nat -C PREROUTING -s 10.1.0.0/16 \
    -p tcp --dport 443 -j "$redfish_chain" 2>/dev/null; then
  iptables -w -t nat -A PREROUTING -s 10.1.0.0/16 \
    -p tcp --dport 443 -j "$redfish_chain"
fi

neighbor_address() {
  target_mac=$1
  # Both the DPU BMC and DPU OS advertise the same modeled MAC on IPv4 and
  # IPv6.  The DNAT rule below is an IPv4 rule, so do not let a link-local
  # IPv6 neighbor win simply because it appears first in the neighbor table.
  if ! neighbors=$(ip -4 neigh show dev "$admin_interface"); then
    echo "could not read NICo DPF Redfish neighbors on $admin_interface" >&2
    return 1
  fi
  printf '%s\n' "$neighbors" | awk -v target_mac="$target_mac" '
    {
      for (field = 1; field < NF; field++) {
        if ($field == "lladdr" && tolower($(field + 1)) == target_mac) {
          print $1
          exit
        }
      }
    }
  '
}

current_redfish_rules=
while :; do
  redfish_rules=
  for mapping in \
    02:00:00:01:00:01:18443 \
    02:00:00:02:00:01:18444 \
    02:00:00:03:00:01:18445; do
    port=${mapping##*:}
    mac=${mapping%:*}
    address=$(neighbor_address "$mac")
    if [ -z "$address" ]; then
      redfish_rules=
      break
    fi
    redfish_rules="$redfish_rules $address:$port"
  done

  if [ -n "$redfish_rules" ] && [ "$redfish_rules" != "$current_redfish_rules" ]; then
    iptables -w -t nat -F "$redfish_chain"
    for rule in $redfish_rules; do
      address=${rule%:*}
      port=${rule##*:}
      iptables -w -t nat -A "$redfish_chain" -d "$address/32" -p tcp \
        -j DNAT --to-destination "192.168.50.250:$port"
    done
    current_redfish_rules=$redfish_rules
  fi
  sleep 1
done
