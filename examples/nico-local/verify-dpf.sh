#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$example_dir/topology.sh"
VM_BIN=${VM_BIN:-$(command -v vm || true)}
namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}
wait_seconds=${NICO_LOCAL_DPF_WAIT_SECONDS:-2700}

host_kube() {
  VM_BIN="$VM_BIN" timeout 30s "$example_dir/guest-kubectl.sh" --request-timeout=20s "$@"
}

dpu_kube() {
  VM_BIN="$VM_BIN" timeout 30s "$example_dir/guest-dpu-kubectl.sh" --request-timeout=20s "$@"
}

: "${NICO_LOCAL_OVS_CNI_IMAGE:?Set the immutable image published by cni-image/publish.sh}"
. "$example_dir/dpu/build/wait-dpf-health.sh"

VM_BIN="$VM_BIN" timeout --kill-after=5s "$((wait_seconds + 5))s" "$example_dir/guest-kubectl.sh" rollout status deployment/dpuservice-controller-manager \
  -n "$namespace" --timeout="${wait_seconds}s"
wait_for_dpf_health

agent_pods=$(dpu_kube get pods -n "$namespace" \
  -l app.kubernetes.io/name=nico-dpu-agent -o json)
for number in $host_numbers; do
  node=$(timeout --kill-after=5s 30s "$VM_BIN" shell "nico-local-dpf-dpu-$number" -- hostname)
  agent_ip=$(printf '%s' "$agent_pods" | jq -er --arg node "$node" '
    [.items[] | select(.spec.nodeName == $node and .metadata.deletionTimestamp == null) |
      select(any(.status.containerStatuses[]?; .name == "nico-dpu-agent" and .ready)) |
      .status.podIP | select(. != null)] |
    first // error("no Ready DPU agent with a pod address on this node")
  ')
  metrics=$(timeout --kill-after=5s 30s "$VM_BIN" shell "nico-local-dpf-dpu-$number" -- \
    curl --fail --silent --show-error --max-time 5 "http://$agent_ip:8888/metrics")
  printf '%s\n' "$metrics" | awk -f "$example_dir/dpu/build/external-fmds.awk" || {
    echo "DPU $number is not using external FMDS; pod readiness alone is insufficient" >&2
    echo '  hint: inspect the agent startup log and FMDS availability before restarting the affected agent' >&2
    exit 1
  }
done

echo "DPF DPU nodes are OperationalReady with a stable OVS rollout and external FMDS connected"
