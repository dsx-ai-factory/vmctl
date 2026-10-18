#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
filter=$example_dir/dpu/build/native-dpf-topology.jq
config=$(jq -cn '{kind:"DPUServiceConfiguration",spec:{deploymentServiceName:"doca-hbn",
  interfaces:(["p0_if","p1_if","pf0hpf_if"] + [range(0;14) | "pf0vf\(.)_if"] | map({name:.,network:"mybrhbn"})),
  serviceConfiguration:{helmChart:{values:{image:{tag:"preserve"},resources:{"nvidia.com/bf_sf":17}}},
    serviceDaemonSet:{annotations:{keep:"me"}}}}}')
[[ $(jq -c -f "$filter" <<<"$config") == "$config" ]]
native_config=$(jq -c 'del(.spec.serviceConfiguration.helmChart.values.resources)' <<<"$config")
[[ $(jq -c -f "$filter" <<<"$native_config") == "$native_config" ]]
template=$(jq -cn '{kind:"DPUServiceTemplate",spec:{deploymentServiceName:"doca-hbn",helmChart:{values:{resources:{"nvidia.com/bf_sf":17}}}}}')
[[ $(jq -c -f "$filter" <<<"$template") == "$template" ]]
if jq '.spec.helmChart.values.resources["nvidia.com/bf_sf"]=16' <<<"$template" |
    jq -f "$filter" >/dev/null 2>&1; then
  echo 'HBN template with insufficient SFs was accepted' >&2; exit 1
fi
for bad in uplink vf count; do
  candidate=$(jq --arg bad "$bad" '
    if $bad == "uplink" then .spec.interfaces |= map(select(.name != "p1_if"))
    elif $bad == "vf" then .spec.interfaces |= map(select(.name != "pf0vf13_if"))
    else .spec.serviceConfiguration.helmChart.values.resources["nvidia.com/bf_sf"] = 16 end' <<<"$config")
  if jq -f "$filter" <<<"$candidate" >/dev/null 2>&1; then
    echo "invalid HBN inventory accepted: $bad" >&2; exit 1
  fi
done
owner=$(jq -cn '{kind:"DPUDeployment",spec:{services:{"doca-hbn":{}},dpus:{bfb:"unchanged"},serviceChains:{switches:[
  (["p0","p0_if"],["p1","p1_if"],["c0pf0","pf0hpf_if"],
    (range(0;14) | ["c0pf0vf\(.)","pf0vf\(.)_if"])) |
  {ports:[{serviceInterface:{matchLabels:{interface:.[0]}}},{service:{name:"doca-hbn",interface:.[1]}}]}
],upgradePolicy:{applyNodeEffect:true}}}}')
[[ $(jq -c -f "$filter" <<<"$owner") == "$owner" ]]
for bad in legacy duplicate omitted; do
  candidate=$(jq --arg bad "$bad" '
    if $bad == "legacy" then .spec.serviceChains.switches[2].ports[0].serviceInterface.matchLabels.interface = "pf0hpf"
    elif $bad == "duplicate" then .spec.serviceChains.switches += [.spec.serviceChains.switches[0]]
    else .spec.serviceChains.switches |= .[:-1] end' <<<"$owner")
  if jq -f "$filter" <<<"$candidate" >/dev/null 2>&1; then
    echo "invalid native service chains accepted: $bad" >&2; exit 1
  fi
done
if jq -n '{kind:"DaemonSet"}' | jq -f "$filter" >/dev/null 2>&1; then
  echo 'topology validation accepted a generated workload' >&2; exit 1
fi

# The entry point only reads owners. Any patch/apply would fail this boundary.
kube() {
  [[ $1 == get ]] || return 1
  case "$2" in
    dpudeployments) jq --argjson item "$owner" '{items:[
      ($item | .metadata.name="native" | .spec.services["doca-hbn"].serviceConfiguration="hbn" | .spec.services["doca-hbn"].serviceTemplate="hbn"),
      ($item | .metadata.name="native-gb200" | .spec.services["doca-hbn"].serviceConfiguration="hbn-gb200" | .spec.services["doca-hbn"].serviceTemplate="hbn-gb200")
    ]}' <<< '{}' ;;
    dpuserviceconfiguration/hbn|dpuserviceconfiguration/hbn-gb200) printf '%s\n' "$native_config" ;;
    dpuservicetemplate/hbn|dpuservicetemplate/hbn-gb200) printf '%s\n' "$template" ;;
    *) return 1 ;;
  esac
}
namespace=dpf-operator-system
source <(sed -n '/^deployments=/,$p' "$example_dir/configure-dpf-topology.sh")
echo 'Native DPF topology is validated without overriding the NICo owner or dropping VF coverage'
