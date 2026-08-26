#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_INTEGRATION_STATE_DIR:?VM_INTEGRATION_STATE_DIR is required}"
readonly TEST_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly VM_BINARY="${VM_INTEGRATION_VM_BINARY:-/usr/local/bin/vm}"

vm() {
  "$VM_BINARY" --state-dir "$VM_INTEGRATION_STATE_DIR" "$@"
}

expect_layers() {
  local image=$1 expected=$2 actual
  actual=$(vm image layers "$image" | wc -l)
  if [[ "$actual" -ne "$expected" ]]; then
    printf '%s has %s layers; expected %s\n' "$image" "$actual" "$expected" >&2
    return 1
  fi
}

printf 'Validating library stack state and image ancestry...\n'
vm stack ps -f "$TEST_DIR/vm.yaml"

expect_layers library/ubuntu-26.04-amd64 1
expect_layers library/ubuntu-26.04-arm64 1
expect_layers library/dhcp 2
expect_layers library/dpu 2
expect_layers library/nat 2
expect_layers library/pxe 2

printf 'Validating amd64 root...\n'
vm shell root-amd64 -- sh -ceu '
  . /etc/os-release
  test "$VERSION_ID" = 26.04
  test "$(uname -m)" = x86_64
  systemctl is-active --quiet sshd-vsock.socket
  ip route show default | grep -Fq "via 10.88.0.1"
  ping -c 3 10.88.0.1
  getent ahostsv4 archive.ubuntu.com >/dev/null
'
printf 'Validating arm64 root...\n'
vm shell root-arm64 -- sh -ceu '
  . /etc/os-release
  test "$VERSION_ID" = 26.04
  test "$(uname -m)" = aarch64
  systemctl is-active --quiet sshd-vsock.socket
  ip route show default | grep -Fq "via 10.88.0.1"
'
printf 'Validating arm64 DPU capability...\n'
vm shell dpu -- sh -ceu '
  . /etc/os-release
  test "$VERSION_ID" = 26.04
  test "$(uname -m)" = aarch64
  systemctl is-active --quiet sshd-vsock.socket
  systemctl is-active --quiet openvswitch-switch
  command -v podman
  command -v ovs-vsctl
  command -v openssl
  command -v nico-hardware-shim
  command -v flint
  systemctl cat nico-hardware-shim.service >/dev/null
  systemctl cat vm-nico-dpu-agent.service >/dev/null
  systemctl cat vm-nico-dhcp-server.service >/dev/null
  test -d /var/lib/hbn/var/support/forge-dhcp
  test -e /usr/lib/aarch64-linux-gnu/libtss2-esys.so.0
  test -e /usr/lib/aarch64-linux-gnu/libtss2-tctildr.so.0
'
printf 'Validating DHCP service...\n'
vm shell dhcp -- sh -ceu '
  systemctl is-active --quiet dnsmasq
  grep -Fq "dhcp-option=option:router,10.88.0.1" /etc/dnsmasq.d/vm.conf
  grep -Fq "server=10.88.0.1" /etc/dnsmasq.d/vm.conf
  grep -Fiq "02:00:00:88:00:10" /var/lib/misc/dnsmasq.leases
  grep -Fiq "02:00:00:88:00:11" /var/lib/misc/dnsmasq.leases
  grep -Fiq "02:00:00:88:00:12" /var/lib/misc/dnsmasq.leases
'
printf 'Validating NAT and DNS services...\n'
vm shell nat -- sh -ceu '
  systemctl is-active --quiet nftables
  systemctl is-active --quiet systemd-resolved
  test "$(sysctl -n net.ipv4.ip_forward)" = 1
  ip -o -4 address show | grep -Fq "10.88.0.1/24"
  grep -Fq "DNSStubListenerExtra=10.88.0.1" /etc/systemd/resolved.conf.d/vm-internal.conf
  sudo nft list ruleset | grep -Fq masquerade
'
printf 'Validating PXE services and payload...\n'
vm shell pxe -- sh -ceu '
  systemctl is-active --quiet nginx
  systemctl is-active --quiet tftpd-hpa
  grep -Fq "http://10.88.0.2/vmlinuz" /srv/tftp/boot.ipxe
  test -s /srv/http/ubuntu-26.04-live-server-amd64.iso
  test -s /srv/http/vmlinuz
  test -s /srv/http/initrd
'
printf 'Validating guest-to-PXE HTTP traffic...\n'
vm shell root-amd64 -- python3 -c \
  'import urllib.request; urllib.request.urlopen("http://10.88.0.2/autoinstall/meta-data", timeout=10).read()'
vm shell pxe -- sudo grep -Fq 'GET /autoinstall/meta-data' /var/log/nginx/access.log

printf 'Validating appliance configuration after a cold stack restart...\n'
vm stack stop -f "$TEST_DIR/vm.yaml"
vm stack up -f "$TEST_DIR/vm.yaml"
vm shell nat -- ip -4 -o address show | grep -Fq '10.88.0.1/24'
vm shell dhcp -- ip -4 -o address show | grep -Fq '10.88.0.3/24'
vm shell pxe -- ip -4 -o address show | grep -Fq '10.88.0.2/24'
vm shell root-amd64 -- ping -c 3 10.88.0.1
vm shell dpu -- systemctl is-active --quiet openvswitch-switch

printf 'All six reusable library images pulled, booted, and passed their live contracts.\n'
