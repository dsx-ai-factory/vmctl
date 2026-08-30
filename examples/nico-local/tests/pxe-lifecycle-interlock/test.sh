#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
fixture=$(mktemp -d "${TMPDIR:-/tmp}/nico-pxe-lifecycle.XXXXXX")
case "$fixture" in
  "${TMPDIR:-/tmp}"/nico-pxe-lifecycle.*) ;;
  *) printf 'Refusing unsafe PXE lifecycle fixture: %s\n' "$fixture" >&2; exit 1 ;;
esac
trap 'rm -rf -- "$fixture"' EXIT HUP INT TERM

mkdir -p "$fixture/bin" "$fixture/state"
cp "$test_dir/testdata/vm" "$fixture/bin/vm"
chmod 0755 "$fixture/bin/vm"

export NICO_TEST_EVENTS=$fixture/events
export NICO_TEST_INSPECT_COUNT=$fixture/inspect-count
export NICO_TEST_RECREATE_CAPTURE=$fixture/recreate.yaml

NICO_TEST_MODE=reset \
VM_BIN=$fixture/bin/vm \
VM_STATE_DIR=$fixture/state \
NICO_LOCAL_DPU_NUMBERS=1 \
NICO_LOCAL_LIFECYCLE_WAIT_SECONDS=5 \
  "$example_dir/pxe-boot-dpus.sh" >"$fixture/reset.stdout"

grep -Fq "observed NICo's onboarding reset" "$fixture/reset.stdout"
[[ $(grep -Fc 'inspect nico-local-dpu-1' "$NICO_TEST_EVENTS") -ge 2 ]]
grep -Fq 'stack down --force -f' "$NICO_TEST_EVENTS"
grep -Fq 'stack up -f' "$NICO_TEST_EVENTS"
grep -Fq '  nico-local-dpu-1:' "$NICO_TEST_RECREATE_CAPTURE"
grep -Fq '  nico-local-dpu-bmc-1:' "$NICO_TEST_RECREATE_CAPTURE"

: >"$NICO_TEST_EVENTS"
rm -f "$NICO_TEST_INSPECT_COUNT" "$NICO_TEST_RECREATE_CAPTURE"
NICO_TEST_MODE=ready \
VM_BIN=$fixture/bin/vm \
VM_STATE_DIR=$fixture/state \
NICO_LOCAL_DPU_NUMBERS=1 \
NICO_LOCAL_LIFECYCLE_WAIT_SECONDS=5 \
  "$example_dir/pxe-boot-dpus.sh" >"$fixture/ready.stdout"

grep -Fq 'already has the behavioral DPU OS' "$fixture/ready.stdout"
if grep -Fq 'stack down' "$NICO_TEST_EVENTS"; then
  printf 'ready DPU was unexpectedly recreated\n' >&2
  exit 1
fi

grep -Fq '"$example_dir/pxe-boot-dpus.sh"' "$example_dir/run.sh"

printf 'NICo-local waits for the onboarding reset before giving PXE a fresh DPU disk.\n'
