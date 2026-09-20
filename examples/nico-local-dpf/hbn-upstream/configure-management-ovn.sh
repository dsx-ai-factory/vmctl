#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Native management CNI configuration, not a DPU/HBN hardware shim.
set -euo pipefail
directory=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
source "$directory/fixture.sh"

configure_management_ovn() {
  local backup resource container configuration
  assert_idle
  # Local gateway mode is for the full software management CNI. Do not change
  # the accelerated dpu-host mode or a DPU-cluster CNI with this helper.
  [[ $(k get daemonset/ovn-kubernetes-node-dpu-host -n ovn-kubernetes \
    -o jsonpath='{.status.desiredNumberScheduled}') == 0 ]] || {
    echo 'Expected standalone management OVN with no accelerated dpu-host nodes' >&2
    return 1
  }
  backup=$(mktemp -d "${TMPDIR:-/tmp}/nico-management-ovn.XXXXXXXX")
  printf 'Management OVN configuration backup: %s\n' "$backup"
  for resource in deployment/ovn-kubernetes-cluster-manager daemonset/ovn-kubernetes-node; do
    configuration=$(k get "$resource" -n ovn-kubernetes -o json)
    printf '%s\n' "$configuration" > "$backup/${resource##*/}.json"
    if [[ $resource == deployment/* ]]; then container=ovnkube-cluster-manager; else container=ovnkube-controller; fi
    jq -e --arg container "$container" '[.spec.template.spec.containers[] |
      select(.name==$container) | .env[]? | select(.name=="OVN_GATEWAY_MODE")] |
      length==1 and (.[0].value=="shared" or .[0].value=="local")' <<<"$configuration" >/dev/null || {
      echo "Unexpected native gateway configuration: $resource" >&2; return 1;
    }
  done
  # The pinned NVIDIA chart hardcodes shared rather than exposing a Helm value.
  # Configure its supported native environment; never patch chart/core source.
  k set env deployment/ovn-kubernetes-cluster-manager -n ovn-kubernetes \
    --containers=ovnkube-cluster-manager OVN_GATEWAY_MODE=local
  k set env daemonset/ovn-kubernetes-node -n ovn-kubernetes \
    --containers=ovnkube-controller OVN_GATEWAY_MODE=local
  k rollout status deployment/ovn-kubernetes-cluster-manager -n ovn-kubernetes --timeout=6m
  k rollout status daemonset/ovn-kubernetes-node -n ovn-kubernetes --timeout=6m
  k get nodes -o json | jq -e '.items | length>0 and all(.[];
    any(.status.conditions[]; .type=="Ready" and .status=="True") and
    ((.metadata.annotations["k8s.ovn.org/l3-gateway-config"]|fromjson).default.mode=="local"))' >/dev/null
  echo 'Management OVN uses native host routing; verify pod-to-BMC and cross-worker traffic before HBN'
}

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
  exec 9>"${HBN_TEST_LOCK:-/run/lock/nico-hbn-upstream.lock}"
  flock --nonblock 9 || { echo 'An HBN test or fixture operation already owns the lab' >&2; exit 1; }
  configure_management_ovn
fi
