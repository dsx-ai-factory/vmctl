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
VM_BIN=${VM_BIN:-$(command -v vm || true)}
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

verify_runtime_cluster_artifacts() {
  expected_vip=192.168.50.232
  stale_vip=192.168.49.232

  cluster_json=$(host_kube get "dpucluster/$cluster" -n "$namespace" -o json)
  [[ $(printf '%s' "$cluster_json" | jq -r \
    '.spec.clusterEndpoint.keepalived.vip') == "$expected_vip" ]] || {
    echo "DPUCluster was not created from the runtime topology" >&2
    return 1
  }

  kubeadm_config=$(host_kube get configmap "$cluster-kubeadmconfig" \
    -n "$namespace" -o json)
  printf '%s' "$kubeadm_config" | jq -er --arg vip "$expected_vip" \
    '.data | tostring | contains($vip)' >/dev/null || {
    echo "tenant kubeadm configuration does not use the runtime DPU cluster VIP" >&2
    return 1
  }
  if printf '%s' "$kubeadm_config" | jq -er --arg vip "$stale_vip" \
      '.data | tostring | contains($vip)' >/dev/null; then
    echo "tenant kubeadm configuration retained the image-time DPU cluster VIP" >&2
    return 1
  fi

  tenant_deployment=$(host_kube get deployment "$cluster" \
    -n "$namespace" -o json)
  printf '%s' "$tenant_deployment" | jq -e --arg expected \
    "--advertise-address=$expected_vip" \
    'any(.spec.template.spec.containers[]?.args[]?; . == $expected)' \
    >/dev/null || {
    echo "tenant API deployment does not advertise the runtime DPU cluster VIP" >&2
    return 1
  }

  keepalived=$(host_kube get daemonset "$cluster-keepalived" \
    -n "$namespace" -o json)
  printf '%s' "$keepalived" | jq -e --arg vip "$expected_vip" \
    'any(.spec.template.spec.initContainers[]?.env[]?;
      .name == "VIRTUAL_IP" and .value == $vip)' >/dev/null || {
    echo "DPF keepalived does not use the runtime DPU cluster VIP" >&2
    return 1
  }

  admin_kubeconfig=$(host_kube get secret "$cluster-admin-kubeconfig" \
    -n "$namespace" -o json)
  if ! printf '%s' "$admin_kubeconfig" | jq -e --arg endpoint \
      "https://$expected_vip:" \
      'any(.data[]; (@base64d | contains($endpoint)))' >/dev/null; then
    echo "tenant admin kubeconfig does not use the runtime DPU cluster VIP" >&2
    return 1
  fi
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
verify_runtime_cluster_artifacts

ensure_multus_crd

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
