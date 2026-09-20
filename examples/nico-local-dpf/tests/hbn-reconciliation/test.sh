#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
fixture=$(mktemp -d /tmp/nico-hbn-reconciliation.XXXXXXXX)
trap 'rm -r -- "$fixture"' EXIT
namespace=dpf-operator-system
wait_seconds=12
helm=${HELM:-helm}
bash "$example_dir/tests/hbn-chart/test-uplink-mtu.sh"
source <(sed -n '/^wait_for_hbn_hardware() {/,/^}/p' "$example_dir/provision-dpf.sh")
host_kube(){ echo 'HBN readiness must not write Argo or pause reconciliation' >&2; return 1; }
dpu_kube(){
  case "$1 $2" in
    'get daemonsets') jq -s '{items:.}' "$fixture/daemonset.json" ;;
    'rollout status')
      [[ $* == *' --timeout=12s' ]] || return 1
      echo rollout >> "$fixture/operations" ;;
    *) echo "Unexpected DPU operation: $1 $2" >&2; return 1 ;;
  esac
}
for enabled in false true; do
  "$helm" template doca-hbn "$example_dir/src/hbn-chart" \
    -f "$example_dir/tests/hbn-chart/testdata/nico-values.yaml" \
    --set "labHardware.enabled=$enabled" |
    python3 -c 'import sys,json,yaml; json.dump(next(d for d in yaml.safe_load_all(sys.stdin) if d["kind"]=="DaemonSet"),sys.stdout)' \
    > "$fixture/daemonset.json"
  if [[ $enabled == false ]]; then
    if wait_for_hbn_hardware >"$fixture/missing.log" 2>&1; then
      echo 'Unadapted native chart unexpectedly accepted' >&2; exit 1
    fi
    grep -Fq 'HBN was rendered without the example hardware chart' "$fixture/missing.log"
    [[ ! -e $fixture/operations ]]
  else
    wait_for_hbn_hardware
    [[ $(<"$fixture/operations") == rollout ]]
  fi
done
echo 'PASS: HBN is ready from the chart; verification never patches DaemonSets or Argo'
