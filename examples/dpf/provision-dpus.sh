#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example=$(cd -- "$(dirname -- "$0")" && pwd)
"$example/scripts/check-host.sh"
vm cp "$example/../nico-local/flavors/doca-on-v1.yaml" dpf-management:/tmp/dpf-flavor.yaml
vm cp "$example/config/dpuset.yaml" dpf-management:/tmp/dpf-dpuset.yaml
vm shell dpf-management -- sudo bash -ceu '
  export KUBECONFIG=/etc/kubernetes/admin.conf
  kubectl apply -f /tmp/dpf-flavor.yaml
  kubectl apply -f /tmp/dpf-dpuset.yaml
'
python3 "$example/scripts/wait-provisioning.py"
