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
device_dir=$(cd -- "$test_dir/.." && pwd)
work=$(mktemp -d)
cleanup() {
    local result=$?
    for role in host bmc; do
        local state=$host_state
        if [[ $role == bmc ]]; then state=$bmc_state; fi
        if [[ -f $work/$role.yaml ]]; then
            if ! vm --state-dir "$state" stack down --force -f "$work/$role.yaml"; then
                echo "TCP test cleanup failed for $role; manifest: $work/$role.yaml" >&2
                result=1
            fi
        fi
    done
    if [[ $result == 0 ]]; then rm -rf "$work"; fi
    exit "$result"
}
trap cleanup EXIT

vm --state-dir "$host_state" image export --output - library/ubuntu-26.04-amd64:latest |
    vm --state-dir "$bmc_state" image import --tag library/ubuntu-26.04-amd64:latest -

for role in host bmc; do
    # JSON string quoting is valid YAML string quoting.
    build_path=$(python3 -c 'import json,sys; print(json.dumps(sys.argv[1]))' "$device_dir")
    cat > "$work/$role.yaml" <<YAML
version: "0.5"
name: rshim-prototype
devices:
  rshim0:
    build: $build_path
vms:
  rshim-$role:
    image: library/ubuntu-26.04-amd64:latest
    accelerator: kvm
    cpus: 1
    memory_mib: 1024
    wait_ready: true
    devices:
      rshim:
        source: rshim0
        port: $role
YAML
done
vm --state-dir "$host_state" stack build -f "$work/host.yaml"
vm --state-dir "$bmc_state" stack build -f "$work/bmc.yaml"
offer=$(vm --state-dir "$host_state" device pair offer --listen 127.0.0.1:27443 --advertise 127.0.0.1:27443 rshim-prototype/rshim0:host)
response=$(vm --state-dir "$bmc_state" device pair accept rshim-prototype/rshim0:bmc "$offer")
vm --state-dir "$host_state" device pair complete rshim-prototype/rshim0:host "$response"
vm --state-dir "$host_state" stack up -f "$work/host.yaml"
vm --state-dir "$bmc_state" stack up -f "$work/bmc.yaml"
bash "$test_dir/test.sh" "$host_state" "$work/host.yaml" "$bmc_state" "$work/bmc.yaml"
echo 'NATIVE_TCP_ACCEPTANCE_PASSED'
