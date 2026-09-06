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
/usr/local/libexec/nico-local-check-published-services

/usr/local/libexec/nico-local-build-pxe-artifacts

# Capture the runtime-attached applications at zero replicas. The lab's first
# boot prepares their Multus configuration before starting API and REST, and
# enrollment starts the discovery services only after Expected Machines exist.
quiesce_deployment() {
  namespace=$1
  deployment=$2
  /snap/bin/microk8s kubectl scale deployment/"$deployment" \
    -n "$namespace" --replicas=0 >/dev/null
  /snap/bin/microk8s kubectl delete pod -n "$namespace" \
    -l "app.kubernetes.io/name=$deployment" \
    --ignore-not-found --grace-period=0 --force --wait=true >/dev/null
}
for deployment in nico-api nico-pxe nico-dhcp nico-bmc-proxy; do
  quiesce_deployment nico-system "$deployment"
done
quiesce_deployment nico-rest nico-rest-api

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
