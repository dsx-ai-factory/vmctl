#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)

# Execute the actual agent patch renderer against local Kubernetes boundaries.
# Accept the old function name so this reproduces the pre-fix identity override.
source <(sed -n '/^configure_dpu_agent_.*() {/,/^}/p' "$example_dir/provision-dpf.sh")
namespace=dpf-operator-system
wait_for_dpu_daemonset() { printf '%s\n' agent; }
application_for_daemonset() { printf '%s\n' agent-application; }
disable_application_self_heal() { echo 'Agent must retain native Argo reconciliation' >&2; return 1; }
dpu_kube() {
  if [[ $1 == get && $2 == daemonset/agent ]]; then
    printf '%s\n' "$agent_json"
  elif [[ $1 == get && $2 == service/hbn ]]; then
    printf '%s\n' '{"spec":{"internalTrafficPolicy":"Local","selector":{"app.kubernetes.io/name":"hbn"},"ports":[{"port":8765,"targetPort":8765,"protocol":"TCP"}]}}'
  elif [[ $1 == patch && $2 == daemonset/agent ]]; then
    jq -e --argjson args "$chart_args" --argjson removals "$expected_mount_removals" '.spec.template.spec |
      .containers[0].args == $args and
      .containers[0].volumeMounts == $removals and
      all(.containers[0].volumeMounts[]; .mountPath != null) and
      .volumes == [{name:"nico-machine-identity","$patch":"delete"}] and
      .hostNetwork == null and .dnsPolicy == "ClusterFirst" and
      .automountServiceAccountToken == null and
      any(.containers[0].env[]; .name == "NVUE_PASSWORD" and
        .value == null and .valueFrom.secretKeyRef.name == "hbn-user-password")' <<<"${!#}" >/dev/null
    patches=$((patches + 1))
  else
    printf 'Unexpected Kubernetes operation: %s %s\n' "$1" "$2" >&2
    return 1
  fi
}
for chart_args in '["run","--hbn-config-mode=nvue-rest"]' \
  '["--config-path=/etc/forge/config.toml","run","--hbn-config-mode=nvue-rest"]'; do
  for identity_mounts in '[]' '[{"name":"nico-machine-identity","mountPath":"/etc/forge/config.toml","subPath":"config.toml"}]'; do
  expected_mount_removals=$(jq -c 'map({name,mountPath,"$patch":"delete"})' <<<"$identity_mounts")
  # The second case is a legitimate chart-owned signing/supplemental config;
  # removing the example override must not strip that chart-owned argument.
  agent_json=$(jq -cn --argjson args "$chart_args" --argjson mounts "$identity_mounts" '
    {spec:{template:{spec:{containers:[{name:"nico-dpu-agent",args:$args,env:[
      {name:"NVUE_HTTPS_ADDRESS",value:"hbn.dpf-operator-system.svc.cluster.local:8765"},
      {name:"NVUE_USERNAME",value:"carbide"},
      {name:"NVUE_PASSWORD",valueFrom:{secretKeyRef:{name:"hbn-user-password",key:"password"}}}
    ]}]}}}} as $chart |
    $chart + {metadata:{annotations:{"kubectl.kubernetes.io/last-applied-configuration":($chart|tojson)}}} |
    .spec.template.spec.hostNetwork = true |
    .spec.template.spec.dnsPolicy = "ClusterFirstWithHostNet" |
    .spec.template.spec.automountServiceAccountToken = false |
    .spec.template.spec.containers[0].args = ["--config-path=/etc/forge/config.toml","run","--stale-example-argument"] |
    .spec.template.spec.containers[0].volumeMounts = ($mounts + [{name:"native-certificates",mountPath:"/opt/forge/certs"}])')
  patches=0
  if declare -F configure_dpu_agent_networking >/dev/null; then
    configure_dpu_agent_networking
  else
    configure_dpu_agent_machine_identity
  fi
  [[ $patches == 1 ]]
  done
done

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
echo 'Normal discovery preserves chart arguments and removes only the legacy per-node identity override'
