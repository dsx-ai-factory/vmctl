#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Select the chart through its DPF owner; never patch generated DaemonSets.
set -euo pipefail
[[ $# -le 1 ]] || { echo 'Usage: configure.sh [OCI_READ_REPOSITORY]' >&2; exit 2; }
repository=${1:-${NICO_DPF_HELM_REPOSITORY:-}}
[[ $repository =~ ^oci://[A-Za-z0-9.-]+(:[0-9]+)?/[A-Za-z0-9._/-]+$ && $repository != */ ]] || {
  echo 'An OCI chart repository without credentials or a trailing slash is required' >&2; exit 2;
}
directory=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
reference=$(python3 - "$directory/Chart.yaml" "$repository" <<'PY'
import sys, yaml
from pathlib import Path
chart = yaml.safe_load(Path(sys.argv[1]).read_text())
print(f'{sys.argv[2]}/{chart["name"]}:{chart["version"]}')
PY
)
kubectl=${NICO_LOCAL_KUBECTL_BIN:-/snap/microk8s/current/kubectl}
kubeconfig=${NICO_LOCAL_KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}
kube(){ "$kubectl" --kubeconfig "$kubeconfig" --request-timeout=30s "$@"; }
objects=$(kube get dpfoperatorconfigs -n "$namespace" -o json)
owner=$(jq -cer '.items | if length == 1 then .[0] else error("expected one DPF operator configuration") end' <<<"$objects")
name=$(jq -er '.metadata.name' <<<"$owner")
# Avoid throttling native health checks past their short deadlines under TCG.
# Keep native requests, memory and timeouts. The chart narrows the OOM query
# to kernel messages so journal volume does not exhaust the native deadline.
patch=$(jq -ce --arg chart "$reference" '{metadata:{resourceVersion:.metadata.resourceVersion},spec:{
  sfcController:{helmChart:$chart},sriovDevicePlugin:{helmChart:$chart},
  monitoring:{nodeProblemDetector:{helmChart:$chart,daemon:{resources:{limits:{cpu:"2"}}}}}}}' <<<"$owner")
kube patch "dpfoperatorconfig/$name" -n "$namespace" --type=merge -p "$patch"
echo 'Selected the hardware-adapter chart and native health-check CPU budget through DPF'
