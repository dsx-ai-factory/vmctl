#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

export DEBIAN_FRONTEND=noninteractive

cloud-init status --wait
apt-get update
apt-get install -y --no-install-recommends \
  curl \
  libtss2-esys-3.0.2-0t64 \
  libtss2-tctildr0t64 \
  linux-image-generic-hwe-24.04 \
  openvswitch-switch \
  openssl \
  podman

# Keep Noble userspace for HBN's nsenter, with a kernel supplying software
# RDMA and fwctl. Telemetry mounts the fwctl class before accessing devices.
install -d -m 0755 /etc/modules-load.d
printf '%s\n' fwctl >/etc/modules-load.d/vm-dpu.conf

install -d -m 0755 \
  /etc/containers/registries.conf.d \
  /usr/local/bin \
  /usr/lib/tmpfiles.d \
  /var/lib/hbn
install -m 0755 /tmp/nico-hardware-shim /usr/local/bin/nico-hardware-shim
install -m 0755 /tmp/nico-flint /usr/local/bin/flint
install -m 0644 \
  /tmp/nico-hardware-shim.service \
  /tmp/vm-nico-dpu-agent.service \
  /tmp/vm-nico-dhcp-server.service \
  /etc/systemd/system/
install -m 0644 \
  /tmp/vm-nico-agent-filesystem.conf \
  /usr/lib/tmpfiles.d/vm-nico-agent-filesystem.conf
systemd-tmpfiles --create /usr/lib/tmpfiles.d/vm-nico-agent-filesystem.conf

# Consumers enable the NICo services only after installing their site trust,
# agent image references, credentials, and machine topology.
systemctl enable openvswitch-switch

# Child builds and final VMs must see their own NoCloud instance identity.
cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
