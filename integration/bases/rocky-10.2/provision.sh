#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

cloud-init status --wait
dnf install -y \
  acl \
  ca-certificates \
  curl \
  dnf-plugins-core \
  edk2-ovmf \
  iproute \
  ipxe-roms-qemu \
  openssh-clients \
  qemu-img \
  qemu-kvm-core \
  socat \
  sudo \
  tar \
  util-linux \
  wireguard-tools \
  xorriso

dnf config-manager --add-repo \
  https://rpm.releases.hashicorp.com/RHEL/hashicorp.repo
dnf install -y packer

ln -s /usr/libexec/qemu-kvm /usr/local/bin/qemu-system-x86_64
usermod --append --groups kvm vm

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
