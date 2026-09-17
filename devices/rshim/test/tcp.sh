#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

# Two independent catalogs and native QEMU endpoints, using TCP on one test host.
# Run only in the disposable test host. Supply unused state directories, except
# that the first must contain library/ubuntu-26.04-amd64:latest.
if [[ $# != 2 ]]; then
    echo 'usage: tcp.sh HOST-STATE BMC-STATE' >&2
    exit 2
fi
host_state=$1
bmc_state=$2
test_dir=$(cd -- "$(dirname -- "$0")" && pwd)
cleanup() {
    local result=$?
    trap - EXIT
    for role in host bmc; do
        local state=$host_state
        if [[ $role == bmc ]]; then state=$bmc_state; fi
        if ! vm --state-dir "$state" stack down --force -f "$test_dir/$role.yaml"; then
            echo "TCP test cleanup failed for $role; manifest: $test_dir/$role.yaml" >&2
            result=1
        fi
    done
    exit "$result"
}
trap cleanup EXIT

vm --state-dir "$host_state" image export --output - library/ubuntu-26.04-amd64:latest |
    vm --state-dir "$bmc_state" image import --tag library/ubuntu-26.04-amd64:latest -

vm --state-dir "$host_state" stack build -f "$test_dir/host.yaml"
vm --state-dir "$bmc_state" stack build -f "$test_dir/bmc.yaml"
offer=$(vm --state-dir "$host_state" device pair offer --listen 127.0.0.1:27443 --advertise 127.0.0.1:27443 rshim-prototype/rshim0:host)
response=$(vm --state-dir "$bmc_state" device pair accept rshim-prototype/rshim0:bmc "$offer")
vm --state-dir "$host_state" device pair complete rshim-prototype/rshim0:host "$response"
vm --state-dir "$host_state" stack up -f "$test_dir/host.yaml"
vm --state-dir "$bmc_state" stack up -f "$test_dir/bmc.yaml"
bash "$test_dir/test.sh" "$host_state" "$test_dir/host.yaml" "$bmc_state" "$test_dir/bmc.yaml"
echo 'NATIVE_TCP_ACCEPTANCE_PASSED'
