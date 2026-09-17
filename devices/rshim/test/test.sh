#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

# Run inside the disposable test host, with its checkout-built vm first in PATH.
# The caller owns stack creation and cleanup; this test also exercises stop/up.
if [[ $# != 2 && $# != 4 ]]; then
    echo 'usage: test.sh STATE STACK [BMC-STATE BMC-STACK]' >&2
    exit 2
fi
state=$1
stack=$2
bmc_state=${3:-$state}
bmc_stack=${4:-$stack}
test_dir=$(cd -- "$(dirname -- "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cc -O2 -Wall -Wextra -Werror -static -o "$work/rshim-check" "$test_dir/check.c"

copy_probe() {
    for machine in rshim-host rshim-bmc; do
        local target_state=$state
        if [[ $machine == rshim-bmc ]]; then target_state=$bmc_state; fi
        vm --state-dir "$target_state" cp "$work/rshim-check" "$machine:/tmp/rshim-check"
    done
}

check() {
    local machine=$1 operation=$2 word=$3 expected=$4 output target_state=$state
    if [[ $machine == rshim-bmc ]]; then target_state=$bmc_state; fi
    output=$(vm --state-dir "$target_state" shell "$machine" -- sudo sh -ceu '
        device=""
        for path in /sys/bus/pci/devices/*; do
            if [ "$(cat "$path/vendor")" = 0x15b3 ] && [ "$(cat "$path/device")" = 0xc2d3 ]; then
                device=$path
                break
            fi
        done
        test -n "$device"
        printf "PCI endpoint: %s\n" "$device"
        /tmp/rshim-check "$device" "$1" "$2"
    ' sh "$operation" "$word")
    printf '%s\n' "$output"
    [[ $output == *"$expected"* ]] || { echo "guest acceptance check failed: $machine $operation" >&2; return 1; }
}

exercise() {
    check rshim-host probe 1122334455667788 'PCI BAR revision, scratch, reset and peer connection passed'
    check rshim-bmc probe ffeeddccbbaa9988 'PCI BAR revision, scratch, reset and peer connection passed'
    check rshim-host send 1122334455667788 'sent 1122334455667788'
    check rshim-bmc receive 1122334455667788 'received 1122334455667788'
    check rshim-bmc send ffeeddccbbaa9988 'sent ffeeddccbbaa9988'
    check rshim-host receive ffeeddccbbaa9988 'received ffeeddccbbaa9988'
    for machine in rshim-host rshim-bmc; do
        local target_state=$state
        if [[ $machine == rshim-bmc ]]; then target_state=$bmc_state; fi
        vm --state-dir "$target_state" inspect "$machine" | python3 -c '
import json, os, sys
machine = json.load(sys.stdin)
path = os.path.join(os.path.dirname(machine["runtime"]["pid_file"]), "device-0.json")
if os.path.lexists(path):
    raise SystemExit("private device launch file was not removed: " + path)
print("private launch material removed after realization")
'
    done
}

copy_probe
exercise
before=$(vm --state-dir "$state" device inspect rshim-prototype/rshim0)
bmc_before=$(vm --state-dir "$bmc_state" device inspect rshim-prototype/rshim0)
vm --state-dir "$state" stack stop -f "$stack"
if [[ $bmc_state != "$state" ]]; then vm --state-dir "$bmc_state" stack stop -f "$bmc_stack"; fi
vm --state-dir "$state" stack up -f "$stack"
if [[ $bmc_state != "$state" ]]; then vm --state-dir "$bmc_state" stack up -f "$bmc_stack"; fi
after=$(vm --state-dir "$state" device inspect rshim-prototype/rshim0)
bmc_after=$(vm --state-dir "$bmc_state" device inspect rshim-prototype/rshim0)
[[ $before == "$after" ]] || { echo 'device identity changed across restart' >&2; exit 1; }
[[ $bmc_before == "$bmc_after" ]] || { echo 'BMC device identity changed across restart' >&2; exit 1; }
copy_probe
exercise
echo 'NATIVE_PCI_ACCEPTANCE_PASSED'
