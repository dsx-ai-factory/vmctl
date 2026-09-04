#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

work_root=$(mktemp -d "${TMPDIR:-/tmp}/vm-l1-shell-retry.XXXXXX")
readonly work_root
cleanup() {
  rm -rf -- "$work_root"
}
trap cleanup EXIT

sleep_count=0
sleep() {
  sleep_count=$((sleep_count + 1))
}

attempt_count=0
disconnect_once() {
  attempt_count=$((attempt_count + 1))
  if [[ "$attempt_count" == 1 ]]; then
    return 255
  fi
}

readonly success_stderr="$work_root/success.stderr"
if ! retry_vm_shell_on_disconnect disconnect_once 2>"$success_stderr"; then
  printf 'L1 vm shell retry did not recover from a transient disconnect.\n' >&2
  exit 1
fi
if [[ "$attempt_count" != 2 || "$sleep_count" != 1 ]]; then
  printf 'L1 vm shell transient disconnect used unexpected retry counts.\n' >&2
  printf '  attempts: %d\n  delays: %d\n' "$attempt_count" "$sleep_count" >&2
  exit 1
fi
if [[ "$(<"$success_stderr")" != \
    'vm shell disconnected with status 255; retrying attempt 2 of 10' ]]; then
  printf 'L1 vm shell transient disconnect emitted an unexpected warning.\n' >&2
  exit 1
fi

attempt_count=0
sleep_count=0
disconnect_forever() {
  attempt_count=$((attempt_count + 1))
  return 255
}

readonly failure_stderr="$work_root/failure.stderr"
set +e
retry_vm_shell_on_disconnect disconnect_forever 2>"$failure_stderr"
status=$?
set -e
if [[ "$status" != 255 ]]; then
  printf 'L1 vm shell persistent disconnect returned %d; expected 255.\n' \
    "$status" >&2
  exit 1
fi
if [[ "$attempt_count" != "$L1_VM_SHELL_MAX_ATTEMPTS" \
    || "$sleep_count" != "$((L1_VM_SHELL_MAX_ATTEMPTS - 1))" ]]; then
  printf 'L1 vm shell persistent disconnect used unexpected retry counts.\n' >&2
  printf '  attempts: %d\n  delays: %d\n' "$attempt_count" "$sleep_count" >&2
  exit 1
fi

attempt_count=0
sleep_count=0
ordinary_failure() {
  attempt_count=$((attempt_count + 1))
  return 42
}

readonly ordinary_stderr="$work_root/ordinary.stderr"
set +e
retry_vm_shell_on_disconnect ordinary_failure 2>"$ordinary_stderr"
status=$?
set -e
if [[ "$status" != 42 || "$attempt_count" != 1 || "$sleep_count" != 0 ]]; then
  printf 'L1 vm shell ordinary failure was unexpectedly retried.\n' >&2
  exit 1
fi
if [[ -s "$ordinary_stderr" ]]; then
  printf 'L1 vm shell ordinary failure emitted a retry warning.\n' >&2
  exit 1
fi

printf 'L1 vm shell disconnect retry check passed.\n'
