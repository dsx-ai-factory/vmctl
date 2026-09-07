#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
fixture=$(mktemp -d "${TMPDIR:-/tmp}/nico-local-vpc-test.XXXXXX")
trap 'rm -rf -- "$fixture"' EXIT HUP INT TERM

cat >"$fixture/vm" <<'SCRIPT'
#!/bin/sh
set -eu
test -n "$VM_STATE_DIR"
test "$1" = shell
machine=$2
shift 3
command=$*

case "$machine:$command" in
  nico-local-host-*:test\ -f\ /run/vm-nico-local-host-ready)
    number=${machine##*-}
    [ "${UNREADY_HOST:-}" != "$number" ] || exit 1
    mkdir -p "$VM_STATE_DIR"
    attempts_file=$VM_STATE_DIR/$machine-ready-attempts
    attempts=0
    [ ! -f "$attempts_file" ] || attempts=$(cat "$attempts_file")
    attempts=$((attempts + 1))
    printf '%s\n' "$attempts" >"$attempts_file"
    [ "$attempts" -gt "${HOST_READY_FAILURES:-0}" ]
    ;;
  nico-local-host-*:ip\ -4\ -o\ address\ show\ dev\ host0)
    number=${machine##*-}
    [ "${UNREACHABLE_HOST:-}" != "$number" ] || exit 1
    case "$number" in
      1) address=10.123.0.3 ;;
      2) address=10.123.0.4 ;;
      3) address=${HOST_3_ACTUAL_ADDRESS:-10.123.0.5} ;;
    esac
    printf '2: host0 inet %s/24 scope global host0\n' "$address"
    ;;
  nico-local-host-*:sudo\ -n\ ip\ neigh\ flush\ dev\ host0) ;;
  nico-local-host-*:*command\ -v\ ping*)
    number=${machine##*-}
    [ "${FAILED_PING_HOST:-}" != "$number" ] || exit 1
    destination=${command##* _ }
    case "$number:$destination" in
      1:10.123.0.4) printf 'reachable\n' ;;
      1:10.123.0.5|3:10.123.0.3) printf 'unreachable\n' ;;
      *) exit 2 ;;
    esac
    ;;
  nico-local-dpu-*:*dump-flows*)
    printf ' cookie=0x0, duration=1.0s, table=0, n_packets=0, actions=NORMAL\n'
    ;;
  nico-local-dpu-*:*)
    number=${machine##*-}
    [ "${UNREACHABLE_DPU:-}" != "$number" ] || exit 1
    case "$number" in
      1|2) printf '100\n' ;;
      3) printf '%s\n' "${DPU_3_VNI:-null}" ;;
    esac
    ;;
  *)
    printf 'unexpected VM command for %s: %s\n' "$machine" "$command" >&2
    exit 2
    ;;
esac
SCRIPT
chmod 0755 "$fixture/vm"

run_verify() {
  VM_BIN="$fixture/vm" \
  VM_STATE_DIR="$fixture/state" \
  NICO_LOCAL_VPC_WAIT_SECONDS=${NICO_LOCAL_VPC_WAIT_SECONDS:-0} \
  NICO_LOCAL_VPC_RETRY_DELAY_SECONDS=${NICO_LOCAL_VPC_RETRY_DELAY_SECONDS:-0} \
    "$example_dir/verify-vpc.sh"
}

run_verify >"$fixture/success"
grep -Fq 'host 3 remains isolated with no allocated dataplane' "$fixture/success"

rm -rf -- "$fixture/state"
HOST_READY_FAILURES=1 NICO_LOCAL_VPC_WAIT_SECONDS=1 run_verify \
  >"$fixture/transient-readiness-output"
for number in 1 2 3; do
  test "$(cat "$fixture/state/nico-local-host-$number-ready-attempts")" = 2
done

if UNREADY_HOST=3 run_verify >"$fixture/unready-output" 2>&1; then
  printf 'VPC verification accepted a host that never became ready.\n' >&2
  exit 1
fi
grep -Fq 'nico-local-host-3 did not become ready within 0s' \
  "$fixture/unready-output"

if UNREACHABLE_DPU=3 run_verify >"$fixture/dpu-output" 2>&1; then
  printf 'VPC verification accepted an inaccessible DPU 3.\n' >&2
  exit 1
fi
grep -Fq 'could not inspect NICo-local DPU 3' "$fixture/dpu-output"

if UNREACHABLE_HOST=3 run_verify >"$fixture/host-output" 2>&1; then
  printf 'VPC verification accepted an inaccessible host 3.\n' >&2
  exit 1
fi
grep -Fq 'could not inspect NICo-local host 3' "$fixture/host-output"

if HOST_3_ACTUAL_ADDRESS=10.123.0.99 run_verify >"$fixture/address-output" 2>&1; then
  printf 'VPC verification accepted the wrong host 3 address.\n' >&2
  exit 1
fi
grep -Fq 'NICo-local host 3 does not own expected address 10.123.0.5' \
  "$fixture/address-output"

if FAILED_PING_HOST=3 run_verify >"$fixture/ping-output" 2>&1; then
  printf 'VPC verification treated a failed host 3 command as isolation.\n' >&2
  exit 1
fi
grep -Fq 'could not test connectivity from NICo-local host 3' "$fixture/ping-output"

printf 'NICo-local VPC isolation verification rejects inaccessible machines.\n'
