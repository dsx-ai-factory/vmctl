#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
cloud-init status --wait
apt-get update
DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends nfs-kernel-server nfs-common python3
systemctl disable --now nfs-server.service
systemctl mask nfs-server.service
install -m 0755 /tmp/vm-nfs-configure /usr/local/sbin/vm-nfs-configure
install -d -m 0755 /etc/nfs.conf.d /etc/exports.d /srv/nfs/vpc
cat >/etc/nfs.conf.d/nico-netris.conf <<'EOF'
[nfsd]
vers2=n
vers3=n
vers4=y
udp=n
tcp=y
EOF
cat >/etc/sysctl.d/90-nico-netris-storage.conf <<'EOF'
net.ipv4.ip_forward=0
net.ipv6.conf.all.forwarding=0
EOF
rm -rf /var/lib/apt/lists/*
cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
