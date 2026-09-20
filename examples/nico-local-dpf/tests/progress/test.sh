#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
fixture=$(mktemp -d /tmp/nico-progress.XXXXXXXX)
trap 'rm -rf "$fixture"' EXIT

for script in provision-dpf.sh verify-dpf.sh; do
  unset NICO_LOCAL_DPF_WAIT_SECONDS
  eval "$(sed -n '/^wait_seconds=/p' "$example_dir/$script")"
  [[ ${wait_seconds:-0} == 2700 ]] || {
    echo "$script must allow 45 minutes for DPU readiness" >&2; exit 1;
  }
  NICO_LOCAL_DPF_WAIT_SECONDS=12
  eval "$(sed -n '/^wait_seconds=/p' "$example_dir/$script")"
  [[ $wait_seconds == 12 ]]
done
if grep -Eq -- '--timeout=(10|15)m' "$example_dir/provision-dpf.sh"; then
  echo 'provisioning still has a shorter hardcoded readiness deadline' >&2; exit 1
fi

# Run in a separate shell so the timing wrapper cannot suppress errexit.
for shell in sh bash; do
  "$shell" -ec '. "$1/progress.sh"; nico_timed_stage ready true' -- "$example_dir" >"$fixture/pass"
  grep -Eq '^TIMING time=.* stage=ready event=start$' "$fixture/pass"
  grep -Eq '^TIMING time=.* stage=ready event=finish elapsed_seconds=[0-9]+ exit=0$' "$fixture/pass"
  status=0
  "$shell" -ec '. "$1/progress.sh"; nico_timed_stage failed sh -c "exit 7"; echo unexpected' \
    -- "$example_dir" >"$fixture/fail" || status=$?
  [[ $status == 7 ]]
  grep -Eq 'stage=failed event=finish elapsed_seconds=[0-9]+ exit=7$' "$fixture/fail"
  ! grep -q unexpected "$fixture/fail"
done

source "$example_dir/progress.sh"
# Observe all DPUs without making mutations or resetting on repeated snapshots.
example_dir=/fixture
timeout() {
  [[ $* == '--kill-after=1s 30s /fixture/guest-kubectl.sh --request-timeout=20s get dpus -n dpf-operator-system -o json' ]]
  echo '{"items":[{"metadata":{"name":"dpu-1"},"status":{"phase":"OS Installing","conditions":[{"type":"OSInstalled","status":"False","lastTransitionTime":"2026-09-18T17:00:00Z"}]}},{"metadata":{"name":"dpu-2"},"status":{"phase":"DPU Cluster Config","conditions":[{"type":"OSInstalled","status":"True","lastTransitionTime":"2026-09-18T17:01:00Z"}]}}]}'
}
tick=0
sleep() { tick=$((tick + 1)); [[ $tick -lt 2 ]] || exit 0; }
(nico_watch_onboarding) >"$fixture/watch"
[[ $(grep -c '^ONBOARD ' "$fixture/watch") == 1 ]]
grep -Fq 'dpu=dpu-1 phase=OS Installing' "$fixture/watch"
grep -Fq 'dpu=dpu-2 phase=DPU Cluster Config OSInstalled=2026-09-18T17:01:00Z' "$fixture/watch"
! grep -q 'OSInstalled=2026-09-18T17:00:00Z' "$fixture/watch"

# run.sh owns the PID returned by `function &`. It must be the actual watcher,
# not a wrapper whose nested subshell survives when the wrapper receives TERM.
sleep() {
  printf '%s\n' "$BASHPID" >"$fixture/observer.pid"
  while :; do command sleep 0.1; done
}
nico_watch_onboarding >"$fixture/background-watch" &
observer=$!
for attempt in {1..50}; do
  [[ ! -s $fixture/observer.pid ]] || break
  command sleep 0.1
done
if [[ ! -s $fixture/observer.pid ]]; then
  kill "$observer"
  wait "$observer" || echo 'warning: test observer exited unsuccessfully' >&2
  echo 'Background observer did not start' >&2
  exit 1
fi
worker=$(<"$fixture/observer.pid")
# Stop the real worker even when testing the broken implementation.
kill "$worker"
wait "$observer"
[[ $worker == "$observer" ]] || {
  echo 'Stopping the owned PID would orphan the onboarding observer' >&2
  exit 1
}
if kill -0 "$observer" 2>/dev/null; then
  echo 'Onboarding observer survived cleanup' >&2
  exit 1
fi
echo 'High-level progress preserves failures, timestamps both DPUs, and allows configurable 45-minute readiness waits'
