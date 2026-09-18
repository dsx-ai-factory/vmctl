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
export PATH="$fixture:$PATH" REQUEST_LOG="$fixture/requests"
run_configure() {
  printf 'test-token\n' | NICO_LOCAL_REST_API=http://lab \
    NICO_LOCAL_VPC_WAIT_SECONDS=0 sh "$repo_root/library/nico/lab/configure-vpc.sh"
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
echo 'Explicit pair allocation does not require a third discovered host; defaults retain isolation checks.'
