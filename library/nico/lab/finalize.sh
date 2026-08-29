#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

cloud-init status --wait
/snap/bin/microk8s status --wait-ready
/usr/local/libexec/vm-nico-wait-registry
/snap/bin/microk8s kubectl rollout status \
  deployment/nico-api -n nico-system --timeout=15m
/snap/bin/microk8s kubectl rollout status \
  deployment/nico-rest-api -n nico-rest --timeout=15m

test -s /tmp/nico-local-dpu-image.vmi
/usr/local/libexec/nico-local-build-pxe-artifacts \
  /tmp/nico-local-dpu-image.vmi
rm -f /tmp/nico-local-dpu-image.vmi

docker system prune --all --force --volumes
rm -rf /var/cache/nico-local-mkosi
sync
fstrim --all --verbose

# Booting this child during construction consumes the control-plane image's staged
# certificate refresh. Restage it so the first real lab boot refreshes against
# the cloud-init-configured admin and fabric topology.
/usr/local/libexec/vm-nico-prepare-certificate-refresh

cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
