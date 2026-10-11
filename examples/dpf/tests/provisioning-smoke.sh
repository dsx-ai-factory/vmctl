#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example=$(cd -- "$(dirname -- "$0")/.." && pwd)
"$example/scripts/check-host.sh"
vm shell dpf-management -- sudo bash -ceu '
  export KUBECONFIG=/etc/kubernetes/admin.conf
  kubectl -n dpf-operator-system wait --for=jsonpath="{.status.phase}"=Ready bfb/repository-os --timeout=1m
  kubectl -n dpf-operator-system wait --for=condition=Ready dpu/worker1-dpu1 dpu/worker2-dpu2 --timeout=10m
  kubectl -n dpf-operator-system wait \
    --for=jsonpath="{.status.operationalConditions[?(@.type==\"OperationalReady\")].status}"=True \
    dpu/worker1-dpu1 dpu/worker2-dpu2 --timeout=10m
  kubectl -n dpf-operator-system wait --for=condition=Ready dpfoperatorconfig/dpfoperatorconfig --timeout=10m
  kubectl wait --for=condition=Ready node/management node/worker1 node/worker2 --timeout=5m
'
vm shell dpf-dpu-cp -- sudo kubectl --kubeconfig=/etc/kubernetes/admin.conf \
  wait --for=condition=Ready node/worker1-dpu1 node/worker2-dpu2 --timeout=10m
printf 'Repository OS provisioning, operational health, and node readiness checks passed.\n'
