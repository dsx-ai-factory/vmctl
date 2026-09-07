#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}
wait_seconds=${NICO_LOCAL_DPF_WAIT_SECONDS:-900}

host_kube() {
  VM_BIN="$VM_BIN" "$example_dir/guest-kubectl.sh" "$@"
}

dpu_kube() {
  VM_BIN="$VM_BIN" "$example_dir/guest-dpu-kubectl.sh" "$@"
}

deadline=$(( $(date +%s) + wait_seconds ))
dpu_json=
while :; do
  if dpu_json=$(host_kube get dpus -n "$namespace" -o json 2>/dev/null) &&
    [ "$(printf '%s' "$dpu_json" | jq '[.items[] | select(.status.phase == "Ready")] | length')" -eq 3 ]; then
    break
  fi
  [ "$(date +%s)" -lt "$deadline" ] || {
    echo "expected three Ready DPF DPU objects" >&2
    [ -z "$dpu_json" ] || printf '%s\n' "$dpu_json" |
      jq -r '.items[] | [.metadata.name, .status.phase] | @tsv' >&2
    exit 1
  }
  sleep 2
done

node_json=
while :; do
  if node_json=$(dpu_kube get nodes -o json 2>/dev/null) &&
    [ "$(printf '%s' "$node_json" | jq '[.items[] | select(any(.status.conditions[]?; .type == "Ready" and .status == "True"))] | length')" -eq 3 ]; then
    break
  fi
  [ "$(date +%s)" -lt "$deadline" ] || {
    echo "expected three Ready nodes in the DPF tenant cluster" >&2
    exit 1
  }
  sleep 2
done

[ "$(host_kube get dpudeployments -n "$namespace" -o json | jq '.items | length')" -ge 1 ] || {
  echo "NICo did not create a DPF DPUDeployment" >&2
  exit 1
}
[ "$(host_kube get dpuservices -n "$namespace" -o json | jq '.items | length')" -ge 6 ] || {
  echo "NICo did not create the six mandatory DPUService objects" >&2
  exit 1
}

expected_images='forge-dpu-agent forge-dhcp-server carbide-fmds otelcol-contrib'
for image in $expected_images; do
  found=false
  for _attempt in $(seq 1 180); do
    if dpu_kube get pods -A -o json |
      jq -e --arg image "/$image:nico-local" \
        '[.items[] |
          select(any(.spec.containers[]?; .image | endswith($image))) |
          .spec.nodeName |
          select(. != null and . != "")
        ] | unique | length == 3' \
        >/dev/null; then
      found=true
      break
    fi
    sleep 2
  done
  [ "$found" = true ] || {
    echo "DPF did not schedule the NICo service image $image on all three nodes" >&2
    if ! dpu_kube get pods -A -o wide >&2; then
      echo "warning: could not collect DPF tenant pod diagnostics" >&2
    fi
    exit 1
  }
done

echo "DPF owns three Ready DPU nodes and has scheduled all four local NICo service workloads"
