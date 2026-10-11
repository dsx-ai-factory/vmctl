#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example=$(cd -- "$(dirname -- "$0")" && pwd)
"$example/scripts/check-host.sh"
umask 077
kubeconfig=$(mktemp)
trap 'rm -f -- "$kubeconfig"' EXIT
vm shell dpf-dpu-cp -- sudo cat /etc/kubernetes/admin.conf >"$kubeconfig"
vm cp "$kubeconfig" dpf-management:/tmp/dpf-cluster-admin.conf
vm cp "$example/config/provisioning.yaml" dpf-management:/tmp/dpf-provisioning.yaml
vm cp "$example/config/inventory.yaml" dpf-management:/tmp/dpf-inventory.yaml
vm cp "$example/scripts/create-bmc-secret.py" dpf-management:/tmp/dpf-create-bmc-secret.py
vm shell dpf-management -- sudo bash -ceu '
  export KUBECONFIG=/etc/kubernetes/admin.conf
  trap "rm -f /tmp/dpf-cluster-admin.conf" EXIT
  install -d -o 65532 -g 65532 -m 0775 /var/lib/dpf/bfb
  kubectl -n dpf-operator-system create secret generic dpu-cluster-1-admin-kubeconfig \
    --from-file=super-admin.conf=/tmp/dpf-cluster-admin.conf --dry-run=client -o yaml | kubectl apply -f -
  kubectl apply --dry-run=server -f /tmp/dpf-provisioning.yaml
  kubectl apply -f /tmp/dpf-provisioning.yaml
  python3 /tmp/dpf-create-bmc-secret.py
  kubectl apply -f /tmp/dpf-inventory.yaml
  kubectl -n dpf-operator-system wait --for=condition=Ready dpucluster/dpu-cluster-1 --timeout=10m
  kubectl -n dpf-operator-system wait --for=jsonpath="{.status.phase}"=Ready bfb/repository-os --timeout=15m
'
