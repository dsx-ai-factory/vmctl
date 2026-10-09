#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Remove the shared parent image's software dataplane from this native-only image.
set -euo pipefail
systemctl disable --now mlx5-backend.service mlx5-ovs.service mlx5-ovsdb.service nico-hardware-shim.service vm-nico-dpu-agent.service vm-nico-dhcp-server.service
rm -f /usr/local/bin/flint /usr/local/bin/nico-hardware-shim /usr/local/bin/mlx5-backend \
  /usr/local/libexec/mlx5-backend-start /usr/local/libexec/mlx5-backend-network \
  /usr/local/libexec/mlx5-ovsdb-prepare \
  /etc/systemd/system/mlx5-backend.service /etc/systemd/system/mlx5-ovs.service \
  /etc/systemd/system/mlx5-ovsdb.service /etc/systemd/system/nico-hardware-shim.service \
  /etc/systemd/system/vm-nico-dpu-agent.service /etc/systemd/system/vm-nico-dhcp-server.service \
  /usr/lib/tmpfiles.d/vm-nico-agent-filesystem.conf
rm -rf /opt/mlx5-ovs
# The parent creates this regular-file placeholder; native MST owns device nodes.
if [[ -f /dev/mst/mt41692_pciconf0 ]]; then rm /dev/mst/mt41692_pciconf0; fi
apt-get purge -y podman
dkms remove -m mlx5-packet-dma -v 1.0 --all
rm -rf /usr/src/mlx5-packet-dma-1.0
systemctl daemon-reload
