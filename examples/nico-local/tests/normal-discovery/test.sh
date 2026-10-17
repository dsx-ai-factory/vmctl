#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
source <(sed -n '/^validate_dpu_agent_networking() {/,/^}/p' "$example_dir/provision-dpf.sh")
namespace=dpf-operator-system
wait_for_dpu_daemonset() { printf '%s\n' agent; }
dpu_kube() {
  case "$1 $2" in
    'get daemonset/agent') printf '%s\n' "$agent_json";;
    'get service/hbn') printf '%s\n' "$service_json";;
    *) echo "Unexpected Kubernetes mutation: $*" >&2; return 99;;
  esac
}
service_json='{"spec":{"internalTrafficPolicy":"Local","selector":{"app.kubernetes.io/name":"hbn"},"ports":[{"port":8765,"targetPort":8765,"protocol":"TCP"}]}}'
agent_json=$(jq -cn '
  {spec:{template:{spec:{containers:[{name:"nico-dpu-agent",args:["run","--hbn-config-mode=nvue-rest"],env:[
    {name:"NVUE_HTTPS_ADDRESS",value:"hbn.dpf-operator-system.svc.cluster.local:8765"},
    {name:"NVUE_USERNAME",value:"carbide"},
    {name:"NVUE_PASSWORD",valueFrom:{secretKeyRef:{name:"hbn-user-password",key:"password"}}}
  ]}]}}}} as $chart |
  $chart + {metadata:{annotations:{"kubectl.kubernetes.io/last-applied-configuration":($chart|tojson)}}}')
validate_dpu_agent_networking
native=$agent_json
for mutation in '.spec.template.spec.containers[0].args = ["run","--stale"]' \
  '.spec.template.spec.automountServiceAccountToken = false' \
  '.spec.template.spec.hostNetwork = true' \
  '.spec.template.spec.dnsPolicy = "ClusterFirstWithHostNet"' \
  '.spec.template.spec.volumes = [{name:"nico-machine-identity"}]' \
  '.spec.template.spec.containers[0].env[1].value = "stale"'; do
  agent_json=$(jq "$mutation" <<<"$native")
  if validate_dpu_agent_networking; then
    echo "Accepted legacy workload override: $mutation" >&2; exit 1
  fi
done
agent_json=$native
service_json=$(jq '.spec.internalTrafficPolicy = "Cluster"' <<<"$service_json")
if validate_dpu_agent_networking; then
  echo 'Accepted a non-local HBN Service' >&2; exit 1
fi

source <(sed -n '/^validate_discovery_mode() {/,/^}/p' "$repo_root/library/nico/lab/attach-nico.sh")
validate_discovery_mode dpf 'allow_insecure_discovery = false'
validate_discovery_mode dpf '  allow_insecure_discovery = false # source-IP identity'
validate_discovery_mode pxe 'allow_insecure_discovery = true'
if validate_discovery_mode dpf 'allow_insecure_discovery = true' 2>/dev/null; then
  echo 'DPF attachment accepted integration-test discovery' >&2; exit 1
fi
if validate_discovery_mode dpf '# allow_insecure_discovery = false' 2>/dev/null; then
  echo 'A commented discovery setting passed attachment validation' >&2; exit 1
fi
if validate_discovery_mode pxe 'allow_insecure_discovery = false' 2>/dev/null; then
  echo 'The unrelated PXE-mode contract changed' >&2; exit 1
fi
if validate_discovery_mode unknown 'allow_insecure_discovery = false' 2>/dev/null; then
  echo 'An unknown provisioning mode passed attachment validation' >&2; exit 1
fi
echo 'Normal discovery validates upstream workloads without repairing them.'
