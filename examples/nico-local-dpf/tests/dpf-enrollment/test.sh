#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
source <(sed -n '/^dpf_enrollment_query() {/,/^}/p; /^wait_for_dpu_node() {/,/^}/p' "$example_dir/provision-dpf.sh")
fixture=$(mktemp -d /tmp/nico-dpf-enrollment.XXXXXXXX)
trap 'rm -rf "$fixture"' EXIT
namespace=dpf-operator-system
VM_BIN=unused
host_kubectl=host-kubectl
dpu_kubectl=dpu-kubectl

date() { cat "$fixture/clock"; }
sleep() { printf '%s\n' "$(( $(date) + $1 ))" >"$fixture/clock"; }
mock_kube() {
  local target=$1 now
  shift
  now=$(date)
  if [[ $scenario == unavailable || ( $scenario == recovery && $now -lt 5 ) ]]; then
    echo 'fixture API unavailable' >&2
    return 1
  fi
  if [[ $scenario == warnings ]]; then
    echo 'fixture kubectl warning on stderr' >&2
  fi
  if [[ $target == host-kubectl ]]; then
    if [[ $scenario == error ]]; then
      echo '{"status":{"phase":"Error","conditions":[{"status":"False","message":"fixture installation failed"}]}}'
    else
      echo '{"status":{"phase":"OS Installing"}}'
    fi
  elif [[ $scenario == ready || $scenario == recovery || $scenario == error || $scenario == late ||
      ( $scenario == slow && $now -ge 1800 ) ]]; then
    echo node/dpu-1
  else
    # kubectl --ignore-not-found returns success with empty output.
    return 0
  fi
}
# Keep the old implementation executable for the red test; it does not use
# the bounded command runner or --ignore-not-found yet.
host_kube() { mock_kube host-kubectl "$@"; }
dpu_kube() {
  local node
  node=$(mock_kube dpu-kubectl "$@") || return
  [[ -n $node ]] || return 1
  printf '%s\n' "$node"
}
timeout() {
  local seconds target
  printf '%s\n' "$*" >>"$fixture/calls"
  [[ $1 == --kill-after=1s ]] || return 2
  seconds=${2%s}
  target=$3
  [[ $seconds -gt 0 && $seconds -le 30 && $4 == "--request-timeout=${seconds}s" ]] || return 2
  shift 4
  if [[ $scenario == hung || ( $scenario == late && $target == dpu-kubectl ) ]]; then
    sleep "$seconds"
    [[ $scenario == late ]] || { echo 'fixture query timed out' >&2; return 124; }
  fi
  mock_kube "$target" "$@"
}
reset() {
  scenario=$1
  printf '0\n' >"$fixture/clock"
  : >"$fixture/calls"
  unset NICO_LOCAL_DPF_ENROLL_WAIT_SECONDS
}

# A slow but successful emulated boot must survive the old 900-poll limit.
reset slow
wait_for_dpu_node dpu-1 >"$fixture/slow.log" 2>&1
[[ $(date) == 1800 ]]
grep -Fq 'deadline 3600s' "$fixture/slow.log"
grep -Fq 'phase=OS Installing' "$fixture/slow.log"
[[ $(wc -l <"$fixture/slow.log") -ge 60 ]]
grep -Fq -- '--request-timeout=30s' "$fixture/calls"
grep -Fq -- '--ignore-not-found' "$fixture/calls"

for scenario in ready recovery; do
  reset "$scenario"
  NICO_LOCAL_DPF_ENROLL_WAIT_SECONDS=12 wait_for_dpu_node dpu-1 >"$fixture/$scenario.log" 2>&1
  [[ $(date) -lt 12 ]]
done
grep -Fq 'fixture API unavailable' "$fixture/recovery.log"

# An Error phase wins even if a stale tenant Node object exists.
reset error
if wait_for_dpu_node dpu-1 >"$fixture/error.log" 2>&1; then
  echo 'accepted a terminal DPF error' >&2; exit 1
fi
[[ $(date) == 0 ]]
grep -Fxq 'DPF failed while waiting for tenant node dpu-1: fixture installation failed' "$fixture/error.log"
if grep -Fq dpu-kubectl "$fixture/calls"; then
  echo 'queried the tenant cluster after a terminal DPF error' >&2; exit 1
fi

# Both sleep and query budgets must fit the remaining wall-clock deadline.
for scenario in absent unavailable warnings hung late; do
  reset "$scenario"
  if NICO_LOCAL_DPF_ENROLL_WAIT_SECONDS=12 wait_for_dpu_node dpu-1 >"$fixture/$scenario.log" 2>&1; then
    echo "accepted $scenario enrollment" >&2; exit 1
  fi
  [[ $(date) == 12 ]]
  grep -Fxq 'timed out after 12s waiting for DPF to create tenant node dpu-1' "$fixture/$scenario.log"
done
grep -Fq -- '12s dpu-kubectl --request-timeout=12s' "$fixture/calls"

for invalid in 0 -1 01 invalid; do
  reset absent
  if NICO_LOCAL_DPF_ENROLL_WAIT_SECONDS=$invalid wait_for_dpu_node dpu-1 >"$fixture/invalid.log" 2>&1; then
    echo "accepted invalid enrollment timeout: $invalid" >&2; exit 1
  fi
  [[ ! -s $fixture/calls ]]
  grep -Fxq 'NICO_LOCAL_DPF_ENROLL_WAIT_SECONDS must be positive decimal seconds' "$fixture/invalid.log"
done
echo 'DPF enrollment uses a configurable deadline, bounded queries, progress, and terminal-error checks'
