#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -eq 0 ]] || {
  echo "usage: $0" >&2
  exit 2
}

example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
. "$example_dir/topology.sh"
repo_root=$(cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$(command -v vm || true)}
namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}
cluster=${NICO_LOCAL_DPF_CLUSTER:-carbide-dpf-cluster}
wait_seconds=${NICO_LOCAL_DPF_WAIT_SECONDS:-2700}
[[ $wait_seconds =~ ^[1-9][0-9]*$ ]] || {
  echo 'NICO_LOCAL_DPF_WAIT_SECONDS must be positive decimal seconds' >&2
  exit 1
}
host_kubectl=$example_dir/guest-kubectl.sh
dpu_kubectl=$example_dir/guest-dpu-kubectl.sh

kube_request() {
  local command=$1
  shift
  case "$1" in
    wait|rollout)
      VM_BIN="$VM_BIN" timeout --kill-after=5s "$((wait_seconds + 5))s" "$command" "$@"
      ;;
    *)
      VM_BIN="$VM_BIN" timeout --kill-after=5s 30s "$command" --request-timeout=20s "$@"
      ;;
  esac
}

host_kube() { kube_request "$host_kubectl" "$@"; }
dpu_kube() { kube_request "$dpu_kubectl" "$@"; }

wait_for_multus_crd() {
  # The upstream Application owns both the CRD and its sync ordering.
  local deadline=$((SECONDS + wait_seconds))
  while (( SECONDS < deadline )); do
    if dpu_kube get crd/network-attachment-definitions.k8s.cni.cncf.io \
      -o json 2>/dev/null | jq -e '
        any(.status.conditions[]?; .type == "Established" and .status == "True")
      ' >/dev/null; then
      return 0
    fi
    sleep 1
  done
  echo 'Timed out waiting for the upstream Multus CRD' >&2
  echo '  hint: inspect the Multus Argo Application and resolve its sync failure' >&2
  return 1
}

wait_for_dpu_daemonset() {
  selector=$1
  description=$2
  local deadline=$((SECONDS + wait_seconds))
  while (( SECONDS < deadline )); do
    daemonset_json=$(dpu_kube get daemonsets -n "$namespace" -l "$selector" \
      -o json 2>/dev/null) || {
      sleep 1
      continue
    }
    daemonset=$(printf '%s' "$daemonset_json" | jq -r '
      [.items[] | select(.metadata.deletionTimestamp == null)] as $eligible |
      ([$eligible[] | select((.status.desiredNumberScheduled // 0) > 0)][0]
        // $eligible[0]).metadata.name // empty
    ')
    if [[ -n "$daemonset" ]]; then
      printf '%s\n' "$daemonset"
      return 0
    fi
    sleep 1
  done
  echo "timed out waiting for $description" >&2
  return 1
}

configure_flannel_interface() {
  service_json=
  local deadline=$((SECONDS + wait_seconds))
  while (( SECONDS < deadline )); do
    if service_json=$(host_kube get dpuservice/flannel -n "$namespace" -o json 2>/dev/null); then
      break
    fi
    sleep 1
  done
  [[ -n "$service_json" ]] || {
    echo "timed out waiting for DPF Flannel DPUService" >&2
    return 1
  }

  # Configure the chart owner. DPF restores Argo selfHeal, so patching the
  # generated DaemonSet loses this setting and selects QEMU's NAT interface.
  flannel_args=$(printf '%s' "$service_json" | jq -cer '
    (.spec.helmChart.values.flannel.flannel.args // ["--ip-masq","--kube-subnet-mgr"])
    | map(select(. != "--iface=oob_net0")) + ["--iface=oob_net0"]
  ')
  patch=$(jq -cn --argjson args "$flannel_args" \
    '{spec:{helmChart:{values:{flannel:{flannel:{args:$args}}}}}}')
  host_kube patch dpuservice/flannel -n "$namespace" \
    --type=merge -p "$patch" >/dev/null
}

wait_for_dpu_rollout() {
  local daemonset
  daemonset=$(wait_for_dpu_daemonset "$1" "$2") || return
  dpu_kube rollout status "daemonset/$daemonset" -n "$namespace" \
    --timeout="${wait_seconds}s" >/dev/null
}

wait_for_virtual_hardware_consumers() {
  local component daemonset
  # The charts put name=... on Pods, not on the DaemonSets themselves.
  for component in sriov-device-plugin sfc-controller; do
    daemonset=$(wait_for_dpu_daemonset "app.kubernetes.io/name=$component" "$component")
    dpu_kube rollout status "daemonset/$daemonset" -n "$namespace" --timeout="${wait_seconds}s" >/dev/null || return
  done
}

wait_for_object_name() {
  resource=$1
  jq_filter=$2
  description=$3
  local deadline=$((SECONDS + wait_seconds))
  while (( SECONDS < deadline )); do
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

dpf_enrollment_query() {
  local deadline=$1 kubectl=$2 now budget
  shift 2
  now=$(date +%s) || return 1
  budget=$((deadline - now))
  (( budget > 0 )) || return 124
  (( budget <= 30 )) || budget=30
  # Bound the complete vm/SSH call as well as the Kubernetes request. Allow
  # at most one additional second to terminate an unresponsive client.
  VM_BIN="$VM_BIN" timeout --kill-after=1s "${budget}s" "$kubectl" \
    --request-timeout="${budget}s" "$@"
}

wait_for_dpu_node() {
  local dpu=$1 wait_seconds=${NICO_LOCAL_DPF_ENROLL_WAIT_SECONDS:-3600}
  local started deadline now next_report remaining delay dpu_json node_name
  local phase previous_phase= message
  [[ $wait_seconds =~ ^[1-9][0-9]*$ ]] || {
    echo 'NICO_LOCAL_DPF_ENROLL_WAIT_SECONDS must be positive decimal seconds' >&2
    return 1
  }
  started=$(date +%s) || return 1
  deadline=$((started + wait_seconds))
  next_report=$started
  printf 'Waiting for DPF tenant node %s (deadline %ss)\n' "$dpu" "$wait_seconds"
  while :; do
    now=$(date +%s) || return 1
    (( now < deadline )) || break
    phase=unavailable
    if dpu_json=$(dpf_enrollment_query "$deadline" "$host_kubectl" \
        get "dpu/$dpu" -n "$namespace" -o json); then
      phase=$(jq -r '.status.phase // "Unknown"' <<<"$dpu_json") || return 1
      if [[ $phase == Error ]]; then
        message=$(jq -r '
          [.status.conditions[]? | select(.status == "False") | .message]
          | map(select(length > 0)) | first // "DPF entered the Error phase"
        ' <<<"$dpu_json") || return 1
        echo "DPF failed while waiting for tenant node $dpu: $message" >&2
        return 1
      fi
    else
      printf 'warning: could not read DPF phase for %s; retrying within deadline\n' "$dpu" >&2
    fi
    now=$(date +%s) || return 1
    (( now < deadline )) || break
    if [[ $phase != "$previous_phase" ]] || (( now >= next_report )); then
      printf 'Waiting for %s: phase=%s elapsed=%ss remaining=%ss\n' \
        "$dpu" "$phase" "$((now - started))" "$((deadline - now))"
      previous_phase=$phase
      next_report=$((now + 30))
    fi
    if [[ $phase != unavailable ]]; then
      if node_name=$(dpf_enrollment_query "$deadline" "$dpu_kubectl" \
          get "node/$dpu" --ignore-not-found -o name); then
        now=$(date +%s) || return 1
        if [[ $node_name == "node/$dpu" ]] && (( now < deadline )); then
          return 0
        fi
      else
        printf 'warning: could not query tenant node %s; retrying within deadline\n' "$dpu" >&2
      fi
    fi
    now=$(date +%s) || return 1
    remaining=$((deadline - now))
    (( remaining > 0 )) || break
    delay=5
    (( delay <= remaining )) || delay=$remaining
    sleep "$delay" || return 1
  done
  echo "timed out after ${wait_seconds}s waiting for DPF to create tenant node $dpu" >&2
  return 1
}

VM_BIN="$VM_BIN" bash "$example_dir/check-native-stack.sh" false

: "${NICO_LOCAL_OVS_CNI_IMAGE:?Set the immutable image published by cni-image/publish.sh}"
VM_BIN="$VM_BIN" KUBECTL_BIN="$example_dir/guest-kubectl.sh" bash "$repo_root/library/nico/lab/build/configure-ovs-cni.sh" "$NICO_LOCAL_OVS_CNI_IMAGE"

host_kube wait --for=jsonpath='{.status.phase}'=Ready \
  "dpucluster/$cluster" -n "$namespace" --timeout="${wait_seconds}s" >/dev/null

wait_for_multus_crd
configure_flannel_interface
wait_for_virtual_hardware_consumers
VM_BIN="$VM_BIN" bash "$example_dir/configure-dpf-topology.sh"
wait_for_dpu_rollout app.kubernetes.io/name=hbn HBN
wait_for_dpu_rollout app.kubernetes.io/name=nico-dpu-agent "NICo DPU agent"

declare -a dpu_names
for number in $host_numbers; do
  serial=$(printf 'MT020000%02d0003' "$number")
  device=$(wait_for_object_name dpudevices \
    ".items[] | select(.spec.serialNumber == \"$serial\") | .metadata.name" \
    "DPUDevice with serial $serial")
  dpu=$(wait_for_object_name dpus \
    ".items[] | select(.spec.dpuDeviceName == \"$device\") | .metadata.name" \
    "DPU allocated to $device")
  dpu_names[$number]=$dpu
done

for number in $host_numbers; do
  dpu=${dpu_names[$number]}
  echo "waiting for DPF to provision $dpu and enroll it in $cluster"
  wait_for_dpu_node "$dpu"
  dpu_kube wait --for=condition=Ready "node/$dpu" --timeout="${wait_seconds}s" >/dev/null
  host_kube wait --for=jsonpath='{.status.phase}'=Ready \
    "dpu/$dpu" -n "$namespace" --timeout="${wait_seconds}s" >/dev/null
done

echo "DPF provisioned $NICO_LOCAL_HOST_COUNT DPU VMs, enrolled their nodes, and reported every DPU Ready"
