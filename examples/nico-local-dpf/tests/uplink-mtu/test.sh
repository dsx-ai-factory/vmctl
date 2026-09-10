#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
if rg -q 'bash.*configure-hbn-uplink-mtu\.sh' "$example_dir/provision-dpf.sh"; then
  echo 'Provisioning must use modeled CNI headroom, not override NICo service-chain MTUs' >&2
  exit 1
fi
filter=$example_dir/dpu/native-uplink-mtu.jq
owner=$(jq -cn '{kind:"DPUDeployment",metadata:{name:"native",resourceVersion:"42"},spec:{
  services:{"doca-hbn":{}},dpus:{flavor:"preserved"},serviceChains:{upgradePolicy:{applyNodeEffect:true},switches:[
    {ports:[{serviceInterface:{matchLabels:{interface:"p1"}}},{service:{name:"doca-hbn",interface:"p1_if"}}],serviceMTU:1500},
    {ports:[{serviceInterface:{matchLabels:{interface:"c0pf0"}}},{service:{name:"doca-hbn",interface:"pf0hpf_if"}}],serviceMTU:1500},
    {ports:[{serviceInterface:{matchLabels:{interface:"p0"}}},{service:{name:"doca-hbn",interface:"p0_if"}}],serviceMTU:1500}
  ]}}}')
patch=$(jq -ce -f "$filter" <<<"$owner")
jq -e '. == [
  {op:"test",path:"/metadata/resourceVersion",value:"42"},
  {op:"add",path:"/spec/serviceChains/switches/0/serviceMTU",value:9000},
  {op:"add",path:"/spec/serviceChains/switches/2/serviceMTU",value:9000}
]' <<<"$patch" >/dev/null
updated=$(jq '.spec.serviceChains.switches[0,2].serviceMTU=9000' <<<"$owner")
[[ $(jq -c -f "$filter" <<<"$updated") == '[]' ]]
for bad in missing duplicate wrong_pair wrong_kind; do
  candidate=$(jq --arg bad "$bad" '
    if $bad == "missing" then .spec.serviceChains.switches |= .[:2]
    elif $bad == "duplicate" then .spec.serviceChains.switches += [.spec.serviceChains.switches[0]]
    elif $bad == "wrong_pair" then .spec.serviceChains.switches[0].ports[1].service.interface="p0_if"
    else .kind="DaemonSet" end' <<<"$owner")
  if jq -f "$filter" <<<"$candidate" >/dev/null 2>&1; then
    echo "Invalid uplink owner accepted: $bad" >&2; exit 1
  fi
done
# Execute the real entry point with only the owning DPUDeployment writable.
kube(){
  if [[ $1 == get && $2 == dpudeployments ]]; then
    jq -cn --argjson item "$owner" '{items:[$item]}'
  elif [[ $1 == patch && $2 == dpudeployment/native ]]; then
    [[ ${!#} == "$patch" ]]
    patches=$((patches + 1))
  else
    echo "Unexpected Kubernetes operation: $1 $2" >&2; return 1
  fi
}
namespace=dpf-operator-system
patches=0
source <(sed -n '/^deployments=/,$p' "$example_dir/configure-hbn-uplink-mtu.sh")
[[ $patches == 1 ]]
owner=$updated
source <(sed -n '/^deployments=/,$p' "$example_dir/configure-hbn-uplink-mtu.sh")
[[ $patches == 1 ]]
echo 'Provisioning leaves native MTUs untouched; the legacy owner-only diagnostic helper remains scoped'
