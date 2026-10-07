#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo_root=$(cd -- "$test_dir/../../../.." && pwd)
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
install -m 0755 "$test_dir/testdata/curl" "$fixture/curl"
grep -Fq 'NICO_LOCAL_VERIFY_UNALLOCATED_HOST=false' "$repo_root/examples/nico-local-dpf/configure-tenant.sh"
grep -Fq 'NICO_LOCAL_VPC_WAIT_SECONDS=${NICO_LOCAL_VPC_WAIT_SECONDS:-1800}' "$repo_root/examples/nico-local-dpf/configure-tenant.sh"
export PATH="$fixture:$PATH" REQUEST_LOG="$fixture/requests"
run_configure() {
  printf 'test-token\n' | NICO_LOCAL_REST_API=http://lab \
    NICO_LOCAL_VPC_WAIT_SECONDS=${TEST_WAIT_SECONDS:-0} sh "$repo_root/library/nico/lab/configure-vpc.sh"
}
NICO_LOCAL_VERIFY_UNALLOCATED_HOST=false run_configure > "$fixture/two-hosts"
grep -Fq 'third-host isolation was not checked' "$fixture/two-hosts"
if grep -Eq '/machine/host3|machineId=host3' "$REQUEST_LOG"; then
  echo 'two-host allocation accessed an out-of-scope third host' >&2
  exit 1
fi
if run_configure > "$fixture/default" 2>&1; then
  echo 'default allocation silently omitted the third-host check' >&2
  exit 1
fi
grep -Fq 'could not resolve discovered Expected Machine nico-local-host-3' "$fixture/default"
if NICO_LOCAL_VERIFY_UNALLOCATED_HOST=typo run_configure > "$fixture/invalid" 2>&1; then
  echo 'invalid third-host selection was accepted' >&2
  exit 1
fi
grep -Fq 'NICO_LOCAL_VERIFY_UNALLOCATED_HOST must be true or false' "$fixture/invalid"
printf '#!/bin/sh\nexit 0\n' > "$fixture/sleep"
chmod +x "$fixture/sleep"
: > "$REQUEST_LOG"
DISCOVERY_MODE=delayed TEST_WAIT_SECONDS=30 NICO_LOCAL_VERIFY_UNALLOCATED_HOST=false \
  run_configure > "$fixture/delayed" 2>&1
grep -Fq 'third-host isolation was not checked' "$fixture/delayed"
test "$(grep -Fc '/expected-machine?' "$REQUEST_LOG")" -ge 2
test "$(grep -Fc '/machine?' "$REQUEST_LOG")" -ge 2
: > "$REQUEST_LOG"
if DISCOVERY_MODE=never NICO_LOCAL_VERIFY_UNALLOCATED_HOST=false \
  run_configure > "$fixture/timeout" 2>&1; then
  echo 'undiscovered host did not time out' >&2
  exit 1
fi
grep -Fxq 'could not resolve discovered Expected Machine nico-local-host-1 with serial 020000010004 within 0s' "$fixture/timeout"
test "$(grep -Fc '/expected-machine?' "$REQUEST_LOG")" -eq 1
: > "$REQUEST_LOG"
if DISCOVERY_MODE=transport-error TEST_WAIT_SECONDS=30 NICO_LOCAL_VERIFY_UNALLOCATED_HOST=false \
  run_configure > "$fixture/transport" 2>&1; then
  echo 'discovery transport failure was accepted' >&2
  exit 1
fi
grep -Fq 'discovery endpoint unavailable' "$fixture/transport"
test "$(grep -Fc '/expected-machine?' "$REQUEST_LOG")" -eq 1
: > "$REQUEST_LOG"
MACHINE_MODE=delayed TEST_WAIT_SECONDS=30 NICO_LOCAL_VERIFY_UNALLOCATED_HOST=false \
  run_configure > "$fixture/initializing" 2>&1
grep -Fq 'allocated nico-local-host-1 as instance instance' "$fixture/initializing"
grep -Fq 'allocated nico-local-host-2 as instance instance' "$fixture/initializing"
: > "$REQUEST_LOG"
MACHINE_MODE=unhealthy NICO_LOCAL_VERIFY_UNALLOCATED_HOST=false \
  run_configure > "$fixture/unhealthy" 2>&1
grep -Fq 'allocated nico-local-host-1 as instance instance' "$fixture/unhealthy"
for mode in never terminal; do
  : > "$REQUEST_LOG"
  if MACHINE_MODE=$mode NICO_LOCAL_VERIFY_UNALLOCATED_HOST=false \
    run_configure > "$fixture/machine-$mode" 2>&1; then
    echo 'unready machine was accepted for allocation' >&2
    exit 1
  fi
  if grep -Fxq '/instance' "$REQUEST_LOG"; then
    echo 'unready machine reached instance creation' >&2
    exit 1
  fi
done
grep -Fxq 'nico-local-host-1 did not become allocatable within 0s (status: Initializing; controller state: HostInitializing/WaitingForPlatformConfiguration)' "$fixture/machine-never"
grep -Fxq 'nico-local-host-1 cannot be allocated (status: Error; controller state: Failed)' "$fixture/machine-terminal"
echo 'Pair allocation waits for discovery, bounds missing hosts, and retains default isolation checks.'
