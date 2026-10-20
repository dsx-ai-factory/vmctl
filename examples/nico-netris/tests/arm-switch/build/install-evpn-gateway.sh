#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
cd "$(dirname "$0")"
install -D -m 755 evpn-gateway.py /usr/local/libexec/netris-evpn-gateway
install -m 644 netris-evpn-gateway.service netris-evpn-gateway.timer /etc/systemd/system/
systemctl daemon-reload
systemctl enable netris-evpn-gateway.timer
if [ "${1:-}" = "--live" ]; then
    systemctl start netris-evpn-gateway.service
    systemctl start netris-evpn-gateway.timer
fi
