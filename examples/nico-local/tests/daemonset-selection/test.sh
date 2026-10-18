#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
source <(sed -n '/^wait_for_dpu_daemonset() {/,/^}/p' "$example_dir/provision-dpf.sh")
namespace=dpf-operator-system
wait_seconds=5
dpu_kube() {
  [[ $1 == get && $2 == daemonsets ]] || return 1
  printf '%s\n' "$fixture"
}
sleep() {
  # Simulate the controller publishing a replacement on the next poll.
  fixture='{"items":[{"metadata":{"name":"replacement"},"status":{"desiredNumberScheduled":0}}]}'
}
assert_selected() {
  local expected=$1 actual
  actual=$(wait_for_dpu_daemonset app.kubernetes.io/name=nico-dpu-agent agent)
  if [[ "$actual" != "$expected" ]]; then
    printf 'Expected eligible DaemonSet %s; selected %s\n' "$expected" "$actual" >&2
    return 1
  fi
}

# A deleting revision can retain a stale positive desired count while its
# offline pods terminate. It must never be chosen for a new template patch.
fixture='{"items":[
  {"metadata":{"name":"retiring","deletionTimestamp":"2026-09-10T09:10:25Z"},"status":{"desiredNumberScheduled":3}},
  {"metadata":{"name":"replacement"},"status":{"desiredNumberScheduled":0}}
]}'
assert_selected replacement

# The fallback path must also exclude deleting zero-desired revisions.
fixture='{"items":[
  {"metadata":{"name":"retiring","deletionTimestamp":"2026-09-10T09:10:25Z"},"status":{"desiredNumberScheduled":0}},
  {"metadata":{"name":"replacement"},"status":{"desiredNumberScheduled":0}}
]}'
assert_selected replacement

# With no eligible revision, keep polling instead of returning the dying one.
fixture='{"items":[{"metadata":{"name":"retiring","deletionTimestamp":"2026-09-10T09:10:25Z"}}]}'
assert_selected replacement

# Preserve the existing preference for the non-deleting scheduled revision.
fixture='{"items":[
  {"metadata":{"name":"not-scheduled"},"status":{"desiredNumberScheduled":0}},
  {"metadata":{"name":"scheduled"},"status":{"desiredNumberScheduled":3}}
]}'
assert_selected scheduled
echo 'DaemonSet selection excludes deleting revisions, including its fallback path'
