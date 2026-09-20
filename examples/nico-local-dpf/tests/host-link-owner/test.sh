#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
source <(sed -n '/^configure_virtual_host_interface() {/,/^}/p' "$example_dir/provision-dpf.sh")
namespace=dpf-operator-system
target=$(jq -cn '{items:[range(-1;14) | . as $vf |
  (if $vf == -1 then "c0pf0" else "c0pf0vf\($vf)" end) as $name |
  {kind:"ServiceInterfaceSet",metadata:{name:$name},spec:{template:{spec:{
    interfaceType:"patch",patch:{
      peerBridge:(if $vf == -1 then "br-vpc" else "br-vf\($vf)" end),
      peerPatchName:(if $vf == -1 then "phost" else "pvf\($vf)" end)
    }
  }}}}]}')
host=$(jq -c '.items |= map(.kind="DPUServiceInterface" | .spec.template.spec = {template:.spec.template})' <<<"$target")
host_kube() {
  [[ $1 == get && $2 == dpuserviceinterfaces ]] || return 1
  printf '%s\n' "$host"
}
dpu_kube() {
  [[ $1 == get && $2 == serviceinterfacesets ]] || return 1
  printf '%s\n' "$target"
}
configure_virtual_host_interface
for bad in legacy peer invalid-uuid missing duplicate pf; do
  candidate=$(jq --arg bad "$bad" '
    if $bad == "legacy" then .items[0].metadata.name = "pf0hpf"
    elif $bad == "peer" then .items[0].spec.template.spec.patch.peerPatchName = "pf0hpf_if"
    elif $bad == "invalid-uuid" then .items[0].spec.template.spec.patch.peerPatchName = "p-host"
    elif $bad == "missing" then .items |= .[:-1]
    elif $bad == "duplicate" then .items += [.items[0]]
    else .items[0].spec.template.spec.interfaceType = "pf" end' <<<"$target")
  if jq -e -f "$example_dir/dpu/native-host-interfaces.jq" <<<"$candidate" >/dev/null; then
    echo "invalid native host interfaces accepted: $bad" >&2; exit 1
  fi
done
echo 'PF and fourteen VF intercepts are validated in both clusters without generated-object patches'
