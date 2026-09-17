#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

if [[ $# != 1 ]]; then
    echo 'usage: local.sh STATE' >&2
    exit 2
fi
state=$1
test_dir=$(cd -- "$(dirname -- "$0")" && pwd)
cleanup() {
    local result=$?
    trap - EXIT
    if ! vm --state-dir "$state" stack down --force -f "$test_dir/vm.yaml"; then
        echo "RShim test cleanup failed; state: $state" >&2
        result=1
    fi
    exit "$result"
}
trap cleanup EXIT
vm --state-dir "$state" stack up -f "$test_dir/vm.yaml"
bash "$test_dir/test.sh" "$state" "$test_dir/vm.yaml"
