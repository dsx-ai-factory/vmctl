#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

export DEBIAN_FRONTEND=noninteractive

cloud-init status --wait
apt-get update
apt-get install -y --no-install-recommends \
  acl \
  apparmor \
  ca-certificates \
  curl \
  gcc-aarch64-linux-gnu \
  gpg \
  iproute2 \
  ipxe-qemu \
  openssh-client \
  qemu-efi-aarch64 \
  qemu-system-arm \
  qemu-system-x86 \
  qemu-user-static \
  qemu-utils \
  socat \
  sudo \
  tar \
  util-linux \
  wireguard-tools \
  xorriso

key_file=$(mktemp)
trap 'rm -f "$key_file"' EXIT
curl -fsSL https://apt.releases.hashicorp.com/gpg \
  | gpg --dearmor --yes --output "$key_file"
install -m 0644 "$key_file" /usr/share/keyrings/hashicorp-archive-keyring.gpg
. /etc/os-release
printf '%s\n' \
  "deb [arch=amd64 signed-by=/usr/share/keyrings/hashicorp-archive-keyring.gpg] https://apt.releases.hashicorp.com ${VERSION_CODENAME} main" \
  >/etc/apt/sources.list.d/hashicorp.list
apt-get update
apt-get install -y --no-install-recommends packer
usermod --append --groups kvm vm

printf '%s\n' 'network: {config: disabled}' \
  >/etc/cloud/cloud.cfg.d/99-disable-network-config.cfg
rm -f /etc/netplan/50-cloud-init.yaml
printf '%s\n' \
  'network:' \
  '  version: 2' \
  '  ethernets:' \
  '    runtime:' \
  '      match:' \
  '        name: "e*"' \
  '      dhcp4: true' \
  '      optional: true' \
  >/etc/netplan/50-vm-integration.yaml

install -d -m 0755 /usr/local/libexec
install -m 0755 /tmp/vm-integration-first-boot \
  /usr/local/libexec/vm-first-boot
install -m 0644 /tmp/vm-vsock-ssh.service \
  /etc/systemd/system/vm-vsock-ssh.service
printf '%s\n' kvm vhost_vsock \
  >/etc/modules-load.d/vm-integration.conf
systemctl enable vm-vsock-ssh.service
loginctl enable-linger vm

cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
