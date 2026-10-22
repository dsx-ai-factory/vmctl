#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run inside management after applying DPFOperatorConfig. The OCI annotation
# client uses the controller's Go trust store, independently of Argo CD.
set -euo pipefail
export KUBECONFIG=/etc/kubernetes/admin.conf
namespace=dpf-operator-system
controller=deployment/dpuservice-controller-manager
kubectl -n "$namespace" create configmap rshim-registry-ca \
    --from-file=registry.crt=/usr/local/share/ca-certificates/rshim-registry.crt \
    --dry-run=client -o yaml | kubectl apply -f -
kubectl -n "$namespace" wait --for=create "$controller" --timeout=180s
# Name-keyed strategic merging preserves the released image, command, other
# containers and existing mounts. Public roots remain available alongside the
# disposable registry CA. These added fields are owned by this fixture.
kubectl -n "$namespace" patch "$controller" --type=strategic \
    --field-manager=rshim-fixture-trust --patch-file=/dev/stdin <<'JSON'
{
  "spec": {"template": {"spec": {
    "containers": [{
      "name": "manager",
      "env": [{"name": "SSL_CERT_DIR", "value": "/etc/rshim-registry-ca:/etc/ssl/certs"}],
      "volumeMounts": [{
        "name": "rshim-registry-ca",
        "mountPath": "/etc/rshim-registry-ca",
        "readOnly": true
      }]
    }],
    "volumes": [{
      "name": "rshim-registry-ca",
      "configMap": {"name": "rshim-registry-ca"}
    }]
  }}}
}
JSON
kubectl -n "$namespace" rollout status "$controller" --timeout=180s
