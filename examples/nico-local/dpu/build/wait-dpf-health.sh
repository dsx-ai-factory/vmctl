#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Sourced by verify-dpf.sh. host_kube and dpu_kube must bound each request.

collect_dpf_health_diagnostics() {
  printf 'Last DPF DPU / tenant node / OVS DaemonSet / DPUDevice snapshots:\n' >&2
  printf '%s\n' "$dpu_json" "$node_json" "$daemonset_json" "$device_json" >&2
  if ! dpu_kube get events -n "$namespace" --sort-by=.lastTimestamp >&2; then
    echo 'warning: could not collect DPU event diagnostics' >&2
  fi
  if ! health_pods=$(dpu_kube get pods -n "$namespace" -o json); then
    echo 'warning: could not list OVS CNI pods for diagnostics' >&2
    return 0
  fi
  if ! ovs_pod_names=$(printf '%s' "$health_pods" | jq -r --arg image "$NICO_LOCAL_OVS_CNI_IMAGE" '
    .items[] | select(any(.spec.containers[]?; .image == $image) or
      any(.metadata.ownerReferences[]?; .kind == "DaemonSet" and (.name | contains("ovs-cni")))) |
    .metadata.name'); then
    echo 'warning: could not select OVS CNI pods for diagnostics' >&2
    return 0
  fi
  for health_pod in $ovs_pod_names; do
    if ! dpu_kube describe "pod/$health_pod" -n "$namespace" >&2; then
      echo "warning: could not describe $health_pod" >&2
    fi
    if ! health_containers=$(printf '%s' "$health_pods" | jq -r --arg pod "$health_pod" '
      .items[] | select(.metadata.name == $pod) | .spec.containers[].name'); then
      echo "warning: could not select containers for $health_pod" >&2
      continue
    fi
    # Request each regular container separately: a successful init container
    # with no previous logs must not prevent collecting the restarted marker.
    for health_container in $health_containers; do
      if ! dpu_kube logs "$health_pod" -n "$namespace" -c "$health_container" --prefix=true --tail=100 >&2; then
        echo "warning: could not collect current logs for $health_pod/$health_container" >&2
      fi
      if ! dpu_kube logs "$health_pod" -n "$namespace" -c "$health_container" --prefix=true --tail=100 --previous >&2; then
        echo "warning: previous logs unavailable for $health_pod/$health_container" >&2
      fi
    done
  done
}

wait_for_dpf_health() {
  stable_seconds=${NICO_LOCAL_DPF_STABLE_SECONDS:-30}
  for duration in "$wait_seconds" "$stable_seconds"; do
    case $duration in ''|*[!0-9]*|0*)
      echo 'DPF wait and stability durations must be positive decimal seconds' >&2
      return 1;;
    esac
  done
  expected_serials=$(
    for number in $host_numbers; do printf 'MT020000%02d0003\n' "$number"; done |
      jq -Rsc 'split("\n") | map(select(length > 0))'
  ) || return 1
  deadline=$(( $(date +%s) + wait_seconds ))
  stable_since=
  previous_boots=
  dpu_json= node_json= daemonset_json= device_json=
  printf 'Waiting for OperationalReady DPUs and a healthy OVS rollout, stable for %ss (deadline %ss)\n' \
    "$stable_seconds" "$wait_seconds"
  while :; do
    if device_json=$(host_kube get dpudevices -n "$namespace" -o json) &&
      dpu_json=$(host_kube get dpus -n "$namespace" -o json) &&
      node_json=$(dpu_kube get nodes -o json) &&
      daemonset_json=$(dpu_kube get daemonsets -n "$namespace" -o json) &&
      printf '%s\n' "$dpu_json" "$node_json" "$daemonset_json" "$device_json" |
        jq -se --argjson expected "$expected_serials" --arg image "$NICO_LOCAL_OVS_CNI_IMAGE" -f "$example_dir/dpu/build/health-ready.jq" >/dev/null; then
      current_boots=$(printf '%s' "$node_json" | jq -c '[.items[] | [.metadata.name, .status.nodeInfo.bootID]] | sort') || return 1
      now=$(date +%s)
      if [ -z "$stable_since" ] || [ "$current_boots" != "$previous_boots" ]; then
        stable_since=$now
        previous_boots=$current_boots
        echo 'All health checks currently pass; observing stability'
      fi
      if [ "$now" -le "$deadline" ] && [ "$((now - stable_since))" -ge "$stable_seconds" ]; then
        return 0
      fi
    else
      [ -z "$stable_since" ] || echo 'Health changed during stabilization; continuing observation'
      stable_since=
    fi
    if [ "$(date +%s)" -ge "$deadline" ]; then
      echo 'DPF health did not stabilize before the deadline' >&2
      collect_dpf_health_diagnostics
      return 1
    fi
    sleep 2
  done
}
