#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run as root inside the disposable host guest only.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
echo '2ec91c4af610bbdf35cf204690ad0120ce85a46f4c443923a1d9a227c9768a03  /tmp/rshim-release' | sha256sum --check
apt-get update
apt-get install -y --no-install-recommends libfuse2t64 libusb-1.0-0 libpci3 libudev1 libcap2 zlib1g python3
if ! modprobe cuse; then
    apt-get install -y --no-install-recommends "linux-modules-extra-$(uname -r)"
    modprobe cuse
fi
modprobe tun
install -m 0755 /tmp/rshim-release /usr/local/sbin/rshim-discovery
cat >/etc/systemd/system/rshim-discovery.service <<'UNIT'
[Unit]
Description=Unmodified DPF 26.4 RShim test daemon
[Service]
ExecStart=/usr/local/sbin/rshim-discovery --force --foreground
TimeoutStopSec=20
UNIT
systemctl daemon-reload
systemctl start rshim-discovery
