#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

export DEBIAN_FRONTEND=noninteractive

cloud-init status --wait
apt-get update
# Keep this layer limited to architecture-neutral DPU workload prerequisites.
# Hardware simulation, firmware behavior, and control-plane agents belong to
# their consuming examples or products.
apt-get install -y --no-install-recommends \
  curl \
  libtss2-esys-3.0.2-0t64 \
  libtss2-tctildr0t64 \
  openvswitch-switch \
  openssl \
  podman

systemctl enable openvswitch-switch

# Child builds and final VMs must see their own NoCloud instance identity.
cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
