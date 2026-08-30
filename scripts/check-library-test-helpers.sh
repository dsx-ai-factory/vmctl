#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly REPOSITORY_DIR="$(cd -- "$SCRIPT_DIR/.." && pwd)"
export VM_LIBRARY_TEST_VM_BINARY=/fixture/vm
export VM_LIBRARY_TEST_STATE_DIR=/fixture/state

# shellcheck source=../library/test-helpers.sh
. "$REPOSITORY_DIR/library/test-helpers.sh"

fail() {
  printf 'Library test helper regression failed\n' >&2
  printf '  reason: %s\n' "$1" >&2
  return 1
}

library_test_vm_with_timeout() {
  shift
  case " $* " in
    *' systemctl is-active '* ) printf 'active\n' ;;
    *) printf 'unexpected fake vm invocation: %s\n' "$*" >&2; return 1 ;;
  esac
}

task_output=$(library_test_task 'wait for fixture service' \
  wait_for_guest_service fixture fixture.service 2 2>&1)
[[ "$task_output" == *'Library test task started: wait for fixture service'* ]] \
  || fail 'a named task did not print its start marker'
[[ "$task_output" == *'Guest service is ready: fixture/fixture.service'* ]] \
  || fail 'an active service was not reported as ready'
[[ "$task_output" == *'Library test task passed: wait for fixture service'* ]] \
  || fail 'a named task did not print its pass marker'

library_test_vm_with_timeout() {
  shift
  case " $* " in
    *' systemctl is-active '* ) printf 'failed\n'; return 3 ;;
    * ) printf 'fixture service diagnostics\n' ;;
  esac
}

if failed_output=$(library_test_task 'wait for failed fixture service' \
    wait_for_guest_service fixture broken.service 2 2>&1); then
  fail 'a failed service was accepted as ready'
fi
[[ "$failed_output" == *'terminal state'* ]] \
  || fail 'a failed service did not report its terminal state'
[[ "$failed_output" == *'fixture service diagnostics'* ]] \
  || fail 'a failed service did not include diagnostic output'
[[ "$failed_output" == *'Library test task failed: wait for failed fixture service'* ]] \
  || fail 'a failed task did not identify itself'

library_test_vm_with_timeout() {
  shift
  case " $* " in
    *' systemctl is-active '* ) printf 'activating\n'; return 3 ;;
    * ) printf 'fixture timeout diagnostics\n' ;;
  esac
}

if timeout_output=$(wait_for_guest_service fixture slow.service 1 2>&1); then
  fail 'an activating service exceeded its timeout without failing'
fi
[[ "$timeout_output" == *'Timed out waiting for a guest service to become ready.'* ]] \
  || fail 'a readiness timeout did not report its cause'
[[ "$timeout_output" == *'timeout seconds: 1'* ]] \
  || fail 'a readiness timeout did not report its bound'

printf 'Library test task and readiness helpers are bounded and diagnostic.\n'
