#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
install -d -m 0755 /etc/netplan
cat > /etc/netplan/60-netris-offline.yaml <<'YAML'
network:
  version: 2
  ethernets:
    enp1s0:
      match:
        macaddress: 52:54:00:6e:05:10
      dhcp4: false
      dhcp6: false
      addresses: [10.78.0.10/24]
      nameservers:
        addresses: [10.78.0.1]
      routes:
        - to: default
          via: 10.78.0.1
      optional: true
YAML
chmod 0600 /etc/netplan/60-netris-offline.yaml
netplan generate
netplan apply
# The isolated network has no router, upstream DNS server, or egress.
# K3s requires a default route; CoreDNS requires a nonempty forwarder setting.
# Cluster-local DNS works even though this upstream address is unreachable.
ip -br address
ip route
python3 /var/lib/netris-enrollment/configure-management-dns.py
systemctl restart netris-bootstrap.service --no-block
