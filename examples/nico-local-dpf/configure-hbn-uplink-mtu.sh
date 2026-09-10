#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Legacy retained-lab diagnostic. Normal provisioning uses modeled CNI MTU
# headroom and does not invoke this service-chain override.
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}
kube(){ bash "$example_dir/guest-kubectl.sh" "$@"; }
deployments=$(kube get dpudeployments -n "$namespace" -o json)
owner=$(jq -cer '[.items[] | select(.spec.services["doca-hbn"] != null)] |
  if length == 1 then .[0] else error("expected one HBN deployment") end' <<<"$deployments")
name=$(jq -er '.metadata.name' <<<"$owner")
patch=$(jq -ce -f "$example_dir/dpu/native-uplink-mtu.jq" <<<"$owner")
if [[ $patch != '[]' ]]; then
  kube patch "dpudeployment/$name" -n "$namespace" --type=json -p "$patch" >/dev/null
fi
echo "Configured native HBN uplink service MTU 9000 on $name; tenant chains and native maintenance policy preserved"
