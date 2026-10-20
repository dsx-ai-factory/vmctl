#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
cd "$(dirname "$0")"
install -d /usr/local/libexec /var/lib/vm-netris-switch /opt/netris/etc/nvue
chmod 700 /var/lib/vm-netris-switch
install -m 755 configure-switch.py /usr/local/sbin/netris-arm-configure
install -m 755 nv-launcher /usr/local/bin/nv
install -m 755 nvue-prototype.py /usr/local/libexec/netris-nv-probe.py
install -m 755 nvue-apply-prototype.py /usr/local/libexec/netris-apply-native.py
install -m 755 boot-native.py /usr/local/libexec/netris-boot-native.py
install -m 755 run-agent-probe.py /usr/local/libexec/netris-run-agent-probe.py
install -m 755 run-monitor.py /usr/local/libexec/netris-run-monitor.py
install -m 755 check-native.py /usr/local/libexec/netris-check-native.py
install -m 644 arm-monitor.ini /opt/netris/etc/arm-monitor.ini
install -m 644 netris-arm-monitor.service /etc/systemd/system/
install -m 644 netris-native-restore.service netris-arm-agent.service netris-arm-agent.timer /etc/systemd/system/
systemctl daemon-reload
systemctl enable netris-native-restore.service netris-arm-agent.timer netris-arm-monitor.service

bash ./install-evpn-gateway.sh
