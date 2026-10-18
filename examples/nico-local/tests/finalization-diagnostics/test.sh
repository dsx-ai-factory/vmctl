#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

test_dir=$(cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(cd -- "$test_dir/../../../.." && pwd)
lab=$repo_root/library/nico/lab/build
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
install -m 0755 "$test_dir/testdata/command.sh" "$fixture/cloud-init"
install -m 0755 "$test_dir/testdata/command.sh" "$fixture/network-diagnostics"
install -m 0755 "$test_dir/testdata/command.sh" "$fixture/registration-diagnostics"
export PATH="$fixture:$PATH"
export VM_NICO_NETWORK_DIAGNOSTICS_COMMAND="$fixture/network-diagnostics"
export NICO_LOCAL_REGISTRATION_DIAGNOSTICS_COMMAND="$fixture/registration-diagnostics"

# Execute the actual finalizer: the first command fails before any host mutation.
for diagnostic_status in 0 7; do
  result=0
  DIAGNOSTIC_STATUS=$diagnostic_status bash "$lab/finalize.sh" >"$fixture/output" 2>&1 || result=$?
  test "$result" -eq 23
  grep -Fxq 'fixture assembly failure' "$fixture/output"
  grep -Fxq 'network-diagnostics' "$fixture/output"
  grep -Fxq 'registration-diagnostics' "$fixture/output"
  test "$(grep -Fc 'NICo lab finalization failed (exit 23); collecting diagnostics.' "$fixture/output")" -eq 1
  if [[ $diagnostic_status == 7 ]]; then
    grep -Fxq 'warning: NICo network snapshot is incomplete; preserving finalization failure' "$fixture/output"
    grep -Fxq 'warning: NICo registration snapshot is incomplete; preserving finalization failure' "$fixture/output"
  fi
done

# Keep the real EXIT handler installed for a late failure and successful exit.
sed '/^cloud-init status --wait/,$d' "$lab/finalize.sh" >"$fixture/header.sh"
for result in 0 37; do
  observed=0
  DIAGNOSTIC_STATUS=0 bash -c 'source "$1"; exit "$2"' _ "$fixture/header.sh" "$result" \
    >"$fixture/output" 2>&1 || observed=$?
  test "$observed" -eq "$result"
  if [[ $result == 0 ]]; then
    test ! -s "$fixture/output"
  else
    grep -Fxq 'registration-diagnostics' "$fixture/output"
  fi
done

# Both the collector and its call sites must be included in the assembled image.
grep -Fq 'source      = "record-registration-state.py"' "$lab/Image.pkr.hcl"
grep -Fq '/usr/local/libexec/nico-local-record-registration-state' "$lab/provision.sh"
PYTHONDONTWRITEBYTECODE=1 python3 "$test_dir/test-collector.py" "$lab/record-registration-state.py"
echo 'Finalization failures capture bounded registration diagnostics and preserve the original exit status.'
