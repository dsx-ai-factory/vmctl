#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

kubectl=${KUBECTL_BIN:-/snap/microk8s/current/kubectl}
kubeconfig=${KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}
cluster=${NICO_LOCAL_DPF_CLUSTER:-carbide-dpf-cluster}
runtime_dir=${NICO_LOCAL_RUNTIME_DIR:-/run}

host_kube() {
  "$kubectl" --kubeconfig "$kubeconfig" "$@"
}

secret=$(host_kube get dpucluster "$cluster" -n "$namespace" \
  -o jsonpath='{.spec.kubeconfig}')
[ -n "$secret" ] || {
  echo "DPF cluster $namespace/$cluster does not have a kubeconfig secret" >&2
  exit 1
}

tenant_kubeconfig=$(mktemp "$runtime_dir/nico-local-dpu-kubeconfig.XXXXXX")
cleanup() {
  rm -f -- "$tenant_kubeconfig"
}
trap cleanup EXIT HUP INT TERM
chmod 0600 "$tenant_kubeconfig"
host_kube get secret "$secret" -n "$namespace" \
  -o 'go-template={{index .data "super-admin.conf" | base64decode}}' \
  >"$tenant_kubeconfig"
[ -s "$tenant_kubeconfig" ] || {
  echo "DPF cluster kubeconfig secret $namespace/$secret is empty" >&2
  exit 1
}

if "$kubectl" --kubeconfig "$tenant_kubeconfig" "$@"; then
  status=0
else
  status=$?
fi
trap - EXIT HUP INT TERM
if ! cleanup; then
  echo "warning: failed to remove temporary DPU cluster kubeconfig" >&2
  [ "$status" -ne 0 ] || status=1
fi
exit "$status"
