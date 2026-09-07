#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -eq 0 ]] || {
  echo "usage: $0" >&2
  exit 2
}

example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}
cluster=${NICO_LOCAL_DPF_CLUSTER:-carbide-dpf-cluster}
host_kubectl=$example_dir/guest-kubectl.sh
dpu_kubectl=$example_dir/guest-dpu-kubectl.sh

host_kube() {
  VM_BIN="$VM_BIN" "$host_kubectl" "$@"
}

dpu_kube() {
  VM_BIN="$VM_BIN" "$dpu_kubectl" "$@"
}

wait_for_application_idle() {
  application=$1
  for _attempt in {1..360}; do
    if application_json=$(host_kube get application "$application" \
        -n "$namespace" -o json 2>/dev/null) &&
      printf '%s' "$application_json" | jq -e '.operation == null' >/dev/null; then
      return 0
    fi
    sleep 1
  done
  echo "timed out waiting for Argo CD application $application to become idle" >&2
  return 1
}

ensure_multus_crd() {
  crd=network-attachment-definitions.k8s.cni.cncf.io
  application=$cluster-multus
  if dpu_kube get "crd/$crd" >/dev/null 2>&1; then
    return 0
  fi

  for _attempt in {1..300}; do
    if host_kube get "application/$application" -n "$namespace" \
        >/dev/null 2>&1; then
      break
    fi
    sleep 1
  done
  host_kube get "application/$application" -n "$namespace" >/dev/null 2>&1 || {
    echo "timed out waiting for DPF Multus application $application" >&2
    return 1
  }

  # Argo CD can exhaust the application's automatic retries while dry-running
  # the NetworkAttachmentDefinition before discovering the CRD rendered by the
  # same upstream chart. Ask Argo CD to sync that chart-owned CRD first, then
  # request the ordinary full sync. No tenant manifest is applied by the host.
  wait_for_application_idle "$application"
  host_kube patch "application/$application" -n "$namespace" --type=merge -p \
    '{"operation":{"sync":{"resources":[{"group":"apiextensions.k8s.io","kind":"CustomResourceDefinition","name":"network-attachment-definitions.k8s.cni.cncf.io"}]}}}' \
    >/dev/null
  dpu_kube wait --for=condition=Established "crd/$crd" --timeout=5m >/dev/null

  wait_for_application_idle "$application"
  host_kube patch "application/$application" -n "$namespace" --type=merge \
    -p '{"operation":{"sync":{"prune":true}}}' >/dev/null
  host_kube wait --for=jsonpath='{.status.sync.status}'=Synced \
    "application/$application" -n "$namespace" --timeout=5m >/dev/null
  host_kube wait --for=jsonpath='{.status.health.status}'=Healthy \
    "application/$application" -n "$namespace" --timeout=5m >/dev/null
}

configure_behavioral_service_networks() {
  # Generic QEMU DPUs do not expose BlueField scalable functions. DPF's veth
  # resource type preserves service-network attachment without asking the
  # tenant scheduler for the nvidia.com/bf_sf device-plugin resource.
  for service_network in mybrsfc-dhcp mybrsfc-fmds; do
    host_kube patch dpuservicenad "$service_network" -n "$namespace" \
      --type=merge -p '{"spec":{"resourceType":"veth"}}' >/dev/null

    for _attempt in {1..300}; do
      if network_json=$(host_kube get dpuservicenad "$service_network" \
          -n "$namespace" -o json 2>/dev/null) &&
        printf '%s' "$network_json" | jq -e '
          .metadata.generation as $generation |
          .spec.resourceType == "veth" and
          any(.status.conditions[]?;
            .type == "Ready" and
            .status == "True" and
            .observedGeneration == $generation)
        ' >/dev/null; then
        break
      fi
      sleep 1
    done

    if ! printf '%s' "${network_json:-}" | jq -e '
        .metadata.generation as $generation |
        .spec.resourceType == "veth" and
        any(.status.conditions[]?;
          .type == "Ready" and
          .status == "True" and
          .observedGeneration == $generation)
      ' >/dev/null; then
      echo "timed out configuring behavioral DPU service network $service_network" >&2
      return 1
    fi
  done
}

wait_for_object_name() {
  resource=$1
  jq_filter=$2
  description=$3
  for _attempt in {1..900}; do
    if ! objects=$(host_kube get "$resource" -n "$namespace" -o json 2>/dev/null); then
      echo "warning: could not list $resource while waiting for $description" >&2
      sleep 1
      continue
    fi
    object_name=$(printf '%s' "$objects" | jq -r "[$jq_filter][0] // empty")
    if [[ -n "$object_name" ]]; then
      printf '%s\n' "$object_name"
      return 0
    fi
    sleep 1
  done
  echo "timed out waiting for $description" >&2
  return 1
}

wait_for_dpu_node() {
  dpu=$1
  for _attempt in {1..900}; do
    if dpu_kube get "node/$dpu" -o name >/dev/null 2>&1; then
      return 0
    fi
    if dpu_json=$(host_kube get "dpu/$dpu" -n "$namespace" -o json 2>/dev/null) &&
      [[ $(printf '%s' "$dpu_json" | jq -r '.status.phase // empty') == Error ]]; then
      message=$(printf '%s' "$dpu_json" | jq -r '
        [.status.conditions[]? | select(.status == "False") | .message]
        | map(select(length > 0)) | first // "DPF entered the Error phase"
      ')
      echo "DPF failed while waiting for tenant node $dpu: $message" >&2
      return 1
    fi
    sleep 1
  done
  echo "timed out waiting for DPF to create tenant node $dpu" >&2
  return 1
}

host_kube wait --for=jsonpath='{.status.phase}'=Ready \
  "dpucluster/$cluster" -n "$namespace" --timeout=15m >/dev/null

ensure_multus_crd
configure_behavioral_service_networks

declare -a dpu_names
for number in 1 2 3; do
  serial=$(printf 'MT020000%02d0003' "$number")
  device=$(wait_for_object_name dpudevices \
    ".items[] | select(.spec.serialNumber == \"$serial\") | .metadata.name" \
    "DPUDevice with serial $serial")
  dpu=$(wait_for_object_name dpus \
    ".items[] | select(.spec.dpuDeviceName == \"$device\") | .metadata.name" \
    "DPU allocated to $device")
  dpu_names[$number]=$dpu
done

for number in 1 2 3; do
  dpu=${dpu_names[$number]}
  echo "waiting for DPF to provision $dpu and enroll it in $cluster"
  wait_for_dpu_node "$dpu"
  dpu_kube wait --for=condition=Ready "node/$dpu" --timeout=10m >/dev/null
  host_kube wait --for=jsonpath='{.status.phase}'=Ready \
    "dpu/$dpu" -n "$namespace" --timeout=10m >/dev/null
done

echo "DPF provisioned three DPU VMs, enrolled their nodes, and reported every DPU Ready"
