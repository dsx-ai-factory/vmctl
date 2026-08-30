#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo_root=$(cd -- "$test_dir/../../../.." && pwd)
wait_script=$repo_root/library/nico/lab/wait-rest-api.sh
work_dir=$(mktemp -d "${TMPDIR:-/tmp}/nico-rest-readiness.XXXXXX")
trap 'rm -rf -- "$work_dir"' EXIT

export PATH="$test_dir/testdata:$PATH"
export NICO_TEST_CURL_ATTEMPT_FILE=$work_dir/attempts
export NICO_LOCAL_REST_WAIT_ATTEMPTS=3
export NICO_LOCAL_REST_RETRY_DELAY_SECONDS=0

export NICO_TEST_CURL_RESULTS='000 503 200'
printf 'disposable-token' |
  bash "$wait_script" 'http://nico-rest.test/site?pageSize=1' \
    2>"$work_dir/retry.stderr"
[[ $(<"$NICO_TEST_CURL_ATTEMPT_FILE") == 3 ]]
grep -Fq 'attempt 1/3, HTTP 000' "$work_dir/retry.stderr"
grep -Fq 'attempt 2/3, HTTP 503' "$work_dir/retry.stderr"

rm -f "$NICO_TEST_CURL_ATTEMPT_FILE"
export NICO_TEST_CURL_RESULTS='401'
if printf 'disposable-token' |
    bash "$wait_script" 'http://nico-rest.test/site?pageSize=1' \
      2>"$work_dir/non-retryable.stderr"; then
  printf 'non-retryable NICo REST response unexpectedly succeeded\n' >&2
  exit 1
fi
[[ $(<"$NICO_TEST_CURL_ATTEMPT_FILE") == 1 ]]
grep -Fq 'non-retryable HTTP 401' "$work_dir/non-retryable.stderr"

rm -f "$NICO_TEST_CURL_ATTEMPT_FILE"
export NICO_TEST_CURL_RESULTS='503'
if printf 'disposable-token' |
    bash "$wait_script" 'http://nico-rest.test/site?pageSize=1' \
      2>"$work_dir/exhausted.stderr"; then
  printf 'unreachable NICo REST service unexpectedly succeeded\n' >&2
  exit 1
fi
[[ $(<"$NICO_TEST_CURL_ATTEMPT_FILE") == 3 ]]
grep -Fq 'did not become reachable after 3 attempts' "$work_dir/exhausted.stderr"

printf 'NICo REST readiness retries transient service publication races.\n'
