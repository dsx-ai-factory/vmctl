#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

trap 'printf "%s\n" "VM-GUEST-ENV/1 ERROR" >/dev/ttyS0' EXIT
. /etc/vm/environment
/usr/local/libexec/vm-library-authorize-key
: "${DHCP_CIDR:?DHCP_CIDR is required}"

interface=${DHCP_INTERFACE:-$(ip -o link show | awk -F': ' '$2 != "lo" {sub(/@.*/, "", $2); print $2; exit}')}
test -n "$interface"

python3 - "$DHCP_CIDR" "$interface" >/run/vm-dhcp-config <<'PYTHON'
import ipaddress
import sys

network = ipaddress.ip_network(sys.argv[1], strict=True)
interface = sys.argv[2]
if network.version != 4 or network.num_addresses < 16:
    raise SystemExit("DHCP_CIDR must be an IPv4 network with at least 16 addresses")
address = lambda offset: str(network.network_address + offset)
print(f"ADDRESS={address(3)}/{network.prefixlen}")
print(f"ROUTER={address(1)}")
print(f"interface={interface}")
print("bind-interfaces")
print("dhcp-authoritative")
print(f"dhcp-range={address(10)},{network.broadcast_address - 2},{network.netmask},12h")
print(f"dhcp-option=option:router,{address(1)}")
print(f"dhcp-option=option:dns-server,{address(3)}")
print(f"server={address(1)}")
print(f"dhcp-boot=boot.ipxe,pxe-server,{address(2)}")
PYTHON

address=$(sed -n 's/^ADDRESS=//p' /run/vm-dhcp-config)
router=$(sed -n 's/^ROUTER=//p' /run/vm-dhcp-config)
sed '/^ADDRESS=/d; /^ROUTER=/d' /run/vm-dhcp-config >/etc/dnsmasq.d/vm.conf
ip address flush dev "$interface" scope global
ip address add "$address" dev "$interface"
ip route replace default via "$router" dev "$interface"
dnsmasq --test
systemctl restart dnsmasq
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
