#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

trap 'printf "%s\n" "VM-GUEST-ENV/1 ERROR" >/dev/ttyS0' EXIT
. /etc/vm/environment
/usr/local/libexec/vm-library-authorize-key
: "${PXE_CIDR:?PXE_CIDR is required}"

interface=${PXE_INTERFACE:-$(ip -o link show | awk -F': ' '$2 != "lo" {sub(/@.*/, "", $2); print $2; exit}')}
test -n "$interface"
eval "$(python3 - "$PXE_CIDR" <<'PYTHON'
import ipaddress
import shlex
import sys
network = ipaddress.ip_network(sys.argv[1], strict=True)
if network.version != 4 or network.num_addresses < 16:
    raise SystemExit("PXE_CIDR must be an IPv4 network with at least 16 addresses")
values = {
    "PXE_ADDRESS": f"{network.network_address + 2}/{network.prefixlen}",
    "PXE_SERVER": str(network.network_address + 2),
    "PXE_ROUTER": str(network.network_address + 1),
    "PXE_DNS": str(network.network_address + 3),
}
for name, value in values.items():
    print(f"{name}={shlex.quote(value)}")
PYTHON
)"

ip address flush dev "$interface" scope global
ip address add "$PXE_ADDRESS" dev "$interface"
ip route replace default via "$PXE_ROUTER" dev "$interface"
printf 'nameserver %s\n' "$PXE_DNS" >/etc/resolv.conf

cat >/srv/tftp/boot.ipxe <<IPXE
#!ipxe
dhcp
kernel http://${PXE_SERVER}/vmlinuz initrd=initrd ip=dhcp url=http://${PXE_SERVER}/ubuntu-26.04-live-server-amd64.iso autoinstall ds=nocloud-net;s=http://${PXE_SERVER}/autoinstall/
initrd http://${PXE_SERVER}/initrd
boot
IPXE

key=$(cat /srv/http/vm-authorized-key)
cat >/srv/http/autoinstall/user-data <<AUTOINSTALL
#cloud-config
autoinstall:
  version: 1
  locale: en_US.UTF-8
  keyboard:
    layout: us
  source:
    id: ubuntu-server-minimal
  apt:
    mirror-selection:
      primary:
        - uri: http://${PXE_SERVER}/ubuntu
          arches: [amd64]
    fallback: offline-install
    geoip: false
  storage:
    layout:
      name: direct
  identity:
    hostname: workload
    username: vm
    password: "\$6\$vm-v0\$5Iyvbze6YM6qgWvnh1f3h1Ej6dC49HOOQxV77zdIsbLMojYcdsGo/NkfSW3FB5NTvntGaRfHyFEsQmfpTtEMr."
  ssh:
    install-server: true
    allow-pw: false
    authorized-keys:
      - ${key}
  user-data:
    disable_root: true
    ssh_pwauth: false
    write_files:
      - path: /etc/sudoers.d/90-vm
        owner: root:root
        permissions: '0440'
        content: |
          vm ALL=(ALL) NOPASSWD:ALL
    runcmd:
      - |
          set -eu
          printf "%s\n" "VM-GUEST-ENV/1 READY" >/dev/ttyS0
  shutdown: reboot
AUTOINSTALL
touch /srv/http/autoinstall/meta-data /srv/http/autoinstall/network-config /srv/http/autoinstall/vendor-data
systemctl restart nginx tftpd-hpa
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
