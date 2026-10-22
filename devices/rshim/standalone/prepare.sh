#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Run as root inside the disposable host guest only.
set -euo pipefail
readonly revision=3635c268efac78e2d62e0e874fb8c9ef3f5bfc0d
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y --no-install-recommends build-essential autoconf automake \
    pkg-config libpci-dev libusb-1.0-0-dev libfuse3-dev curl ca-certificates python3
if ! modprobe cuse; then
    apt-get install -y --no-install-recommends "linux-modules-extra-$(uname -r)"
    modprobe cuse
fi
modprobe tun
install -d /opt/rshim-discovery
cd /opt/rshim-discovery
curl --fail --location --retry 3 \
    "https://codeload.github.com/Mellanox/rshim-user-space/tar.gz/$revision" \
    -o source.tar.gz
echo '91c695696e74a765c7e37ffa994a034924b795f7dc7ff481f4da459112ed6825  source.tar.gz' | sha256sum --check
tar -xzf source.tar.gz --strip-components=1
bash bootstrap.sh
./configure
make -j4
install -m 0755 src/rshim /usr/local/sbin/rshim-discovery
cat >/etc/systemd/system/rshim-discovery.service <<'UNIT'
[Unit]
Description=Unmodified upstream RShim discovery test daemon
[Service]
ExecStart=/usr/local/sbin/rshim-discovery --force --foreground --log-level 4
TimeoutStopSec=20
UNIT
systemctl daemon-reload
systemctl start rshim-discovery
