#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
KUBECTL_BIN=${KUBECTL_BIN:-/snap/microk8s/current/kubectl}
KUBECONFIG=${KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}

kube() {
  "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" "$@"
}

rms_exec() {
  local pod
  pod=$(kube -n lab-system get pods -l app=rms-api-server \
    --field-selector=status.phase=Running --sort-by=.metadata.creationTimestamp \
    -o name | tail -n 1)
  pod=${pod#pod/}
  [[ -n "$pod" ]] || {
    echo "no running RMS API server Pod was found" >&2
    return 1
  }
  kube -n lab-system exec "$pod" -- "$@"
}

VM_BIN=${VM_BIN:-vm} \
  VM_STATE_DIR=${VM_STATE_DIR:-$repo_root/.state} \
  "$example_dir/verify-vms.sh"
if ! kube -n lab-system get pod rms-api-server-rms-local -o jsonpath='{.status.phase}' \
  2>/dev/null | grep -qx Running; then
  kube -n lab-system rollout status deployment/rms-api-server --timeout=2m
fi
rms_exec /usr/local/bin/rack_manager_client 127.0.0.1 8801 --insecure version

rows=$(cat "$example_dir/rms-switch.csv")
rms_status=$(rms_exec sh -ec \
  'printf "%s\n" "$1" >/tmp/rms-switch.csv; /usr/local/bin/rack_manager_client 127.0.0.1 8801 --insecure switch app_status /tmp/rms-switch.csv' \
  -- "$rows")
printf '%s\n' "$rms_status"
[[ $(grep -cFx '  error_message: ' <<<"$rms_status") == 3 ]]
[[ $(grep -cE '^  status_json: .+' <<<"$rms_status") == 3 ]]

echo "RMS reached all three NVOS appliances and returned NMX-C application status"
