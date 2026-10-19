#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
# Run as root inside the disposable controller. Preserve its existing egress.
install -m 0600 /dev/stdin /etc/netplan/60-netris-management.yaml <<'YAML'
network:
  version: 2
  ethernets:
    netris-management:
      match:
        macaddress: "52:54:00:6e:04:10"
      addresses: [10.77.0.10/24]
      dhcp4: false
      dhcp6: false
      optional: true
YAML
netplan generate
netplan apply
ip -br address
