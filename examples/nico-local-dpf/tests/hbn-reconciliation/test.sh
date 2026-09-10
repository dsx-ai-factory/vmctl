#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
fixture=$(mktemp -d /tmp/nico-hbn-reconciliation.XXXXXXXX)
trap 'rm -r -- "$fixture"' EXIT
namespace=dpf-operator-system
native=$(jq -cn '
  (["p0_if","p1_if","pf0hpf_if"] + [range(0;14) | "pf0vf\(.)_if"] | map({interface:.})) as $networks |
  {metadata:{name:"native",resourceVersion:"42",annotations:{"argocd.argoproj.io/tracking-id":"native:apps/DaemonSet:ns/native"}},spec:{template:{
    metadata:{annotations:{"k8s.v1.cni.cncf.io/networks":($networks|tojson)}},
    spec:{affinity:{keep:"native"},volumes:[{name:"host",hostPath:{path:"/"}}],
      containers:[{name:"doca-hbn",image:"native-hbn",args:["keep"],resources:{requests:{"nvidia.com/bf_sf":"17"}}},{name:"other",image:"keep"}],
      initContainers:[{name:"hbn-init",image:"native-hbn",args:["keep-init"]},{name:"hbn-sidecar",restartPolicy:"Always",image:"keep-sidecar"}]}
  }}}')
source <(sed -n '/^application_for_daemonset() {/,/^}/p; /^disable_application_self_heal() {/,/^}/p; /^configure_hbn_host_namespace() {/,/^}/p' "$example_dir/provision-dpf.sh")
host_kube(){ echo 'HBN hardware setup must not write Argo or pause reconciliation' >&2; return 1; }
dpu_kube(){
  case "$1 $2" in
    'get daemonsets') jq -cn --argjson native "$native" '{items:[$native]}' ;;
    'create configmap') printf '%s\n' '{}' ;;
    'apply -f') jq -e . >/dev/null ;;
    'patch daemonset/native')
      [[ " $* " == *' --type=strategic '* && " $* " == *' --field-manager=nico-local-hardware '* ]]
      printf '%s\n' "${!#}" > "$fixture/patch.json"
      ;;
    'rollout status') return 0 ;;
    *) echo "Unexpected DPU operation: $1 $2" >&2; return 1 ;;
  esac
}
configure_hbn_host_namespace
jq -e '
  .metadata.resourceVersion == "42" and
  (.spec | keys) == ["template"] and
  (.spec.template | keys) == ["spec"] and
  (.spec.template.spec |
    (keys | sort) == ["containers","hostPID","initContainers","volumes"] and
    .hostPID == true and
    (.containers | length) == 1 and
    (.containers[0] | .name == "doca-hbn" and .args == null and .image == null and .resources == null and
      all(.volumeMounts[]; .readOnly == true)) and
    (.volumes | length) == 5 and all(.volumes[]; .name | startswith("nico-")) and
    (.initContainers | map(.name) | sort) == ["hbn-init","nico-local-hbn-supervisor"] and
    (.initContainers[] | select(.name == "hbn-init") | .image == null and .args == null))
' "$fixture/patch.json" >/dev/null
echo 'HBN hardware setup keeps Argo active and owns only additive shim fields, with a concurrency guard'
