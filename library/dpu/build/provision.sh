#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

export DEBIAN_FRONTEND=noninteractive

cloud-init status --wait
apt-get update
apt-get install -y --no-install-recommends \
  curl \
  build-essential \
  ethtool \
  libtss2-esys-3.0.2-0t64 \
  libtss2-tctildr0t64 \
  openvswitch-switch \
  openssl \
  podman

bash /tmp/build-go-tools.sh

# Preserve software OVS before DPF installs its own DOCA OVS binaries.
install -d -m 0755 /opt/mlx5-ovs/bin
for tool in ovs-vswitchd ovsdb-server ovsdb-tool ovs-vsctl ovs-ofctl ovs-appctl; do
  install -m 0755 "$(command -v "$tool")" "/opt/mlx5-ovs/bin/$tool"
done
install -m 0644 /usr/share/openvswitch/vswitch.ovsschema /opt/mlx5-ovs/vswitch.ovsschema

# Keep Noble userspace for HBN and use the vendor driver for representor
# miss_rl_cfg. Its runtime DKMS package also supplies fwctl for telemetry.
bash /tmp/install-mlx5-driver.sh
install -d -m 0755 /usr/src/mlx5-packet-dma-1.0
install -m 0644 /tmp/mlx5_packet_dma.c /usr/src/mlx5-packet-dma-1.0/
install -m 0644 /tmp/mlx5-packet-dma.Makefile /usr/src/mlx5-packet-dma-1.0/Makefile
install -m 0644 /tmp/mlx5-packet-dma.dkms.conf /usr/src/mlx5-packet-dma-1.0/dkms.conf
packet_kernel=$(sed -n 's/^kernel=//p' /usr/share/vm/dpu-driver)
dkms add -m mlx5-packet-dma -v 1.0
dkms build -m mlx5-packet-dma -v 1.0 -k "$packet_kernel"
dkms install -m mlx5-packet-dma -v 1.0 -k "$packet_kernel"
install -d -m 0755 /etc/modules-load.d
printf '%s\n' mlx5_core fwctl >/etc/modules-load.d/vm-dpu.conf

install -d -m 0755 \
  /etc/containers/registries.conf.d \
  /usr/local/bin \
  /usr/lib/tmpfiles.d \
  /var/lib/hbn
install -m 0755 /tmp/nico-hardware-shim /usr/local/bin/nico-hardware-shim
install -d -m 0755 /usr/local/libexec
install -m 0755 /tmp/mlx5-backend /usr/local/bin/mlx5-backend
install -m 0755 /tmp/mlx5-backend-start /tmp/mlx5-backend-network /tmp/mlx5-ovsdb-prepare /usr/local/libexec/
install -m 0644 /tmp/mlx5-backend.service /tmp/mlx5-ovs.service /tmp/mlx5-ovsdb.service /etc/systemd/system/
install -m 0755 /tmp/nico-flint /usr/local/bin/flint
install -m 0644 \
  /tmp/vm-dpu-mst.service \
  /tmp/nico-hardware-shim.service \
  /tmp/vm-nico-dpu-agent.service \
  /tmp/vm-nico-dhcp-server.service \
  /etc/systemd/system/
install -m 0644 \
  /tmp/vm-nico-agent-filesystem.conf \
  /usr/lib/tmpfiles.d/vm-nico-agent-filesystem.conf
systemd-tmpfiles --create /usr/lib/tmpfiles.d/vm-nico-agent-filesystem.conf

install -d -m 0755 /opt/forge /usr/local/libexec
bash /tmp/build-scout.sh /tmp/nico-revision /opt/forge/forge-scout
install -D -m 0644 /tmp/nico-revision /usr/share/vm/scout-revision
install -m 0755 /tmp/nico-local-dpf-media-seed /usr/local/libexec/nico-local-dpf-media-seed
install -m 0755 /tmp/nico-local-firmware-installer /usr/local/libexec/nico-local-firmware-installer
install -m 0755 /tmp/nico-local-hardware-init /usr/local/libexec/nico-local-hardware-init

# Consumers enable the NICo services only after installing their site trust,
# agent image references, credentials, and machine topology.
systemctl enable openvswitch-switch vm-dpu-mst.service

rm -rf -- /tmp/dpu-go-source /tmp/vmctl-go-cache

# Child builds and final VMs must see their own NoCloud instance identity.
cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
