#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

export DEBIAN_FRONTEND=noninteractive

cloud-init status --wait
apt-get update
apt-get install -y --no-install-recommends ca-certificates cloud-init openssh-server socat sudo

printf '%s\n' 'network: {config: disabled}' >/etc/cloud/cloud.cfg.d/99-disable-network-config.cfg
rm -f /etc/netplan/50-cloud-init.yaml
cat >/etc/netplan/50-vm-library.yaml <<'NETPLAN'
network:
  version: 2
  ethernets:
    runtime:
      match:
        name: "e*"
      dhcp4: true
      optional: true
NETPLAN

install -m 0644 /tmp/vm-vsock-ssh.service /etc/systemd/system/vm-vsock-ssh.service
systemctl enable ssh vm-vsock-ssh.service

# Child builds and final VMs must see their own NoCloud instance identity.
cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id

