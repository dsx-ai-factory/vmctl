#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}
kube() { timeout --kill-after=5s 30s bash "$example_dir/guest-kubectl.sh" --request-timeout=20s "$@"; }
deployments=$(kube get dpudeployments -n "$namespace" -o json)
owners=$(jq -ec '[.items[] | select(.spec.services["doca-hbn"] != null)] |
  if length > 0 then . else error("expected an HBN deployment") end' <<<"$deployments")
# NICo creates HBN owners for both standard and GB200 hardware.
while IFS= read -r owner; do
  name=$(jq -er '.metadata.name' <<<"$owner")
  config_name=$(jq -er '.spec.services["doca-hbn"].serviceConfiguration' <<<"$owner")
  config=$(kube get "dpuserviceconfiguration/$config_name" -n "$namespace" -o json)
  template_name=$(jq -er '.spec.services["doca-hbn"].serviceTemplate' <<<"$owner")
  template=$(kube get "dpuservicetemplate/$template_name" -n "$namespace" -o json)
  # NICo owns these objects and recreates their native inventory at startup.
  # Site TOML selects typed intercept bridging; do not override its render here.
  jq -e -f "$example_dir/dpu/build/native-dpf-topology.jq" <<<"$config" >/dev/null
  jq -e -f "$example_dir/dpu/build/native-dpf-topology.jq" <<<"$template" >/dev/null
  jq -e -f "$example_dir/dpu/build/native-dpf-topology.jq" <<<"$owner" >/dev/null
  echo "Validated NICo's native dual-uplink/intercept topology: $name"
done <<<"$(jq -c '.[]' <<<"$owners")"
