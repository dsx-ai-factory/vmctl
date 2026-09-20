#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Called at image construction and launch, after site-config writers and before NICo starts.
# Does not publish charts, restart workloads or patch DPF/Argo-owned objects.
set -euo pipefail
[[ $# -le 1 ]] || { echo 'Usage: configure-site.sh [OCI_READ_REPOSITORY]' >&2; exit 2; }
repository=${1:-}
if [[ -z $repository ]]; then
  # Same TLS facade and repository path used by provision-lab.sh for Argo.
  repository=${NICO_DPF_HELM_REPOSITORY:?NICO_DPF_HELM_REPOSITORY is required}
  [[ $repository == oci://*/* ]] || { echo 'Expected an OCI Helm repository' >&2; exit 1; }
  repository=${repository#oci://}
  registry=${repository%%/*}
  repository="oci://${registry%:*}:32443/${repository#*/}"
fi
directory=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
kubectl=${NICO_LOCAL_KUBECTL_BIN:-/snap/microk8s/current/kubectl}
kubeconfig=${NICO_LOCAL_KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
kube() { "$kubectl" --kubeconfig "$kubeconfig" --request-timeout=30s "$@"; }
# Materialize the validated result before any write: a failed filter must not
# produce a partial apply. Preserve resourceVersion for concurrency checking.
configured=$(kube get configmap nico-api-site-config-files -n nico-system -o json |
  python3 "$directory/select-chart.py" site-config --repository "$repository")
printf '%s\n' "$configured" | kube replace -f - >/dev/null
echo 'Selected the example HBN chart in NICo site configuration; NICo must read it at startup.'
