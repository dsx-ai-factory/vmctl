#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}
kube() { bash "$example_dir/guest-kubectl.sh" "$@"; }
deployments=$(kube get dpudeployments -n "$namespace" -o json)
owner=$(jq -er '[.items[] | select(.spec.services["doca-hbn"] != null)] |
  if length == 1 then .[0] else error("expected one HBN deployment") end' <<<"$deployments")
name=$(jq -er '.metadata.name' <<<"$owner")
config_name=$(jq -er '.spec.services["doca-hbn"].serviceConfiguration' <<<"$owner")
config=$(kube get "dpuserviceconfiguration/$config_name" -n "$namespace" -o json)
template_name=$(jq -er '.spec.services["doca-hbn"].serviceTemplate' <<<"$owner")
template=$(kube get "dpuservicetemplate/$template_name" -n "$namespace" -o json)
# NICo owns these objects and recreates their native inventory at startup.
# Site TOML selects typed intercept bridging; do not override its render here.
jq -e -f "$example_dir/dpu/native-dpf-topology.jq" <<<"$config" >/dev/null
jq -e -f "$example_dir/dpu/native-dpf-topology.jq" <<<"$template" >/dev/null
jq -e -f "$example_dir/dpu/native-dpf-topology.jq" <<<"$owner" >/dev/null
flavor_name=$(jq -er '.spec.dpus.flavor' <<<"$owner")
flavor=$(kube get "dpuflavor/$flavor_name" -n "$namespace" -o json)
budget=$(jq -cn --argjson deployment "$owner" --argjson flavor "$flavor" \
  '{deployment:$deployment,flavor:$flavor}' | python3 "$example_dir/dpu/sf-budget.py")
printf 'Validated SF budget per DPU: %s required, %s configured\n' \
  "$(jq -r .required <<<"$budget")" "$(jq -r .configured <<<"$budget")"
echo "Validated NICo's native dual-uplink/intercept topology: $name"
