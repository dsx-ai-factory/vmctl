#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
namespace=dpf-operator-system
wait_seconds=12
source <(sed -n '/^wait_for_dpu_daemonset() {/,/^}/p' "$EXAMPLE/provision-dpf.sh")
source <(sed -n '/^wait_for_virtual_hardware_consumers() {/,/^}/p' "$EXAMPLE/provision-dpf.sh")

dpu_kube() {
  case "$1 $2" in
    'get daemonsets')
      [[ "$3 $4 $5 $7 $8" == "-n $namespace -l -o json" ]] || return 1
      jq --arg selector "$6" '
        ($selector | split("=")) as [$key, $value] |
        {items: [.items[] | select(.metadata.labels[$key] == $value)]}
      ' "$CONSUMER_FIXTURE/daemonsets.json"
      ;;
    'get daemonset/'*)
      [[ "$3 $4 $5 $6" == "-n $namespace -o json" ]] || return 1
      jq -e --arg name "${2#daemonset/}" '.items[] | select(.metadata.name == $name)' \
        "$CONSUMER_FIXTURE/daemonsets.json"
      ;;
    'rollout status')
      [[ "$4 $5 $6" == "-n $namespace --timeout=12s" ]] || return 1
      printf '%s\n' "$3" >>"$CONSUMER_FIXTURE/rollouts"
      ;;
    *) echo "Unexpected DPU operation: $*" >&2; return 1 ;;
  esac
}

sleep() {
  # An empty selector result is the regression; do not wait five minutes.
  echo 'No rendered DaemonSet matched the provisioning selector' >&2
  exit 1
}

wait_for_virtual_hardware_consumers
