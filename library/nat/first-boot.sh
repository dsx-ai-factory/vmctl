#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

trap 'printf "%s\n" "VM-GUEST-ENV/1 ERROR" >/dev/ttyS0' EXIT
. /etc/vm/environment
/usr/local/libexec/vm-library-authorize-key
: "${NAT_CIDR:?NAT_CIDR is required}"

uplink=${NAT_UPLINK_INTERFACE:-$(ip -4 route show default | awk '{print $5; exit}')}
internal=${NAT_INTERNAL_INTERFACE:-$(ip -o link show | awk -F': ' -v uplink="$uplink" '$2 != "lo" {sub(/@.*/, "", $2); if ($2 != uplink) {print $2; exit}}')}
if [ -z "$uplink" ]; then
    uplink=$(ip -o link show | awk -F': ' -v internal="$internal" '$2 != "lo" {sub(/@.*/, "", $2); if ($2 != internal) {print $2; exit}}')
fi
test -n "$internal"
test -n "$uplink"
test "$internal" != "$uplink"

address=$(python3 - "$NAT_CIDR" <<'PYTHON'
import ipaddress
import sys
network = ipaddress.ip_network(sys.argv[1], strict=True)
if network.version != 4 or network.num_addresses < 4:
    raise SystemExit("NAT_CIDR must be an IPv4 network with at least 4 addresses")
print(f"{network.network_address + 1}/{network.prefixlen}")
PYTHON
)
ip address flush dev "$internal" scope global
ip address add "$address" dev "$internal"
resolver_address=${address%/*}
install -d -m 0755 /etc/systemd/resolved.conf.d
cat >/etc/systemd/resolved.conf.d/vm-internal.conf <<RESOLVED
[Resolve]
DNSStubListenerExtra=$resolver_address
RESOLVED
systemctl restart systemd-resolved
sysctl -w net.ipv4.ip_forward=1 >/dev/null
cat >/etc/nftables.conf <<NFT
table inet vm_nat {
  chain postrouting {
    type nat hook postrouting priority srcnat; policy accept;
    oifname "$uplink" masquerade
  }
}
NFT
nft -c -f /etc/nftables.conf
systemctl restart nftables
if [ ! -e /etc/systemd/system/vm-guest-environment.service ]; then
    cat >/etc/systemd/system/vm-guest-environment.service <<'UNIT'
[Unit]
Description=Apply the vm guest environment on boot
Wants=network-online.target
After=network-online.target

[Service]
Type=oneshot
ExecStart=/usr/local/libexec/vm-first-boot

[Install]
WantedBy=multi-user.target
UNIT
    systemctl daemon-reload
    systemctl enable vm-guest-environment.service >/dev/null
fi
printf "%s\n" "VM-GUEST-ENV/1 READY" >/dev/ttyS0
trap - EXIT
