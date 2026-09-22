#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
filter=$example_dir/dpu/native-dpf-topology.jq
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
owner=$(jq -cn '{kind:"DPUDeployment",spec:{services:{"doca-hbn":{}},dpus:{bfb:"unchanged",flavor:"native-flavor"},serviceChains:{switches:[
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

# Exercise the executable entry point and guest adapter used by run.sh. Any
# mutation or unexpected guest command must fail at the VM boundary.
fixtures=$(mktemp -d)
trap 'rm -rf "$fixtures"' EXIT
jq --argjson item "$owner" '{items:[$item | .metadata.name="native" | .spec.services["doca-hbn"].serviceConfiguration="hbn" | .spec.services["doca-hbn"].serviceTemplate="hbn"]}' <<< '{}' >"$fixtures/deployment.json"
printf '%s\n' "$native_config" >"$fixtures/config.json"
printf '%s\n' "$template" >"$fixtures/template.json"
cat >"$fixtures/vm" <<'VM'
#!/usr/bin/env bash
set -euo pipefail
[[ $1 == shell && $2 == nico-local-dpf-nico && $3 == -- &&
   $4 == sudo && $5 == /snap/bin/microk8s && $6 == kubectl && $7 == get ]]
fixtures=$(dirname -- "$0")
case "$8" in
  dpudeployments) cat "$fixtures/deployment.json" ;;
  dpuserviceconfiguration/hbn) cat "$fixtures/config.json" ;;
  dpuservicetemplate/hbn) cat "$fixtures/template.json" ;;
  dpuflavor/native-flavor) printf '%s\n' '{"metadata":{"name":"native-flavor"},"spec":{"nvconfig":[{"parameters":["PF_TOTAL_SF=63"]}]}}' ;;
  *) exit 1 ;;
esac
VM
chmod +x "$fixtures/vm"
VM_BIN="$fixtures/vm" "$example_dir/configure-dpf-topology.sh"
echo 'Native DPF topology is validated without overriding the NICo owner or dropping VF coverage'
