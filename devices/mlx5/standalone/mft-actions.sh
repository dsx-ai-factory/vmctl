#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Assertions around unchanged vendor commands, not replacements for them.
set -euo pipefail
client=''
for path in /sys/bus/pci/devices/*; do
    if [[ $(cat "$path/vendor") == 0x15b3 && $(cat "$path/device") == 0xa2dc ]]; then
        [[ -z $client ]] || { echo 'Multiple client PFs.' >&2; exit 1; }
        client=${path##*/}
    fi
done
[[ -n $client ]] || { echo 'Client PF is missing.' >&2; exit 1; }
install -d -m 0755 /var/tmp/mft-traces
raw=$(mktemp /var/tmp/mft-traces/privilege.XXXXXX)
printf 'MLNX_RAW_TLV_FILE\n0x03000204 0x07000083 0x00000000 0x00000000\n' > "$raw"
chmod 0644 "$raw"
run() {
    local result=0
    output=$(mktemp /var/tmp/mft-traces/action.XXXXXX)
    chmod 0644 "$output"
    printf 'Official MFT action:'
    printf ' %q' "$@"
    printf '\n'
    timeout 30s strace -f -qq -s 128 -e trace=openat,pread64,pwrite64,mmap,ioctl \
        -o "$output.log" "$@" > "$output.out" 2>&1 || result=$?
    cat "$output.out"
    return "$result"
}
denied() {
    local result=0
    run "$@" || result=$?
    [[ $result -ne 0 && $result -ne 124 ]]
    grep -qi 'method.*not supported' "$output.out"
}
case ${1:?expected mode, privilege, restrict, nv, set-nv, deny-nv, or deny-privilege} in
    mode)
        expected=${2:?expected RESTRICTED or PRIVILEGED}
        [[ $expected == RESTRICTED || $expected == PRIVILEGED ]]
        # mlxprivhost can silently default to PRIVILEGED if get_raw fails.
        # Independently require its underlying official read to succeed.
        run mlxconfig -d "$client" -f "$raw" --yes get_raw
        run mlxprivhost -d "$client" query
        grep -Eq "^level[[:space:]]*:[[:space:]]*$expected[[:space:]]*$" "$output.out"
        observed=$(/usr/local/libexec/mlx5-standalone client query)
        python3 - "$observed" "$expected" <<'PY'
import json, sys
state = json.loads(sys.argv[1])
expected = {"RESTRICTED": "zero-trust", "PRIVILEGED": "trusted-host"}[sys.argv[2]]
if state["mode"] != expected:
    raise SystemExit(f"MFT and custom control disagree: {state!r}")
print(f"Shared control authority: {state}")
PY
        ;;
    privilege|restrict) run mlxprivhost -d "$client" "$1" ;;
    nv)
        expected=${2:?expected VF count}
        [[ $expected =~ ^([0-9]|[12][0-9]|3[0-2])$ ]]
        run mlxconfig -d "$client" query NUM_OF_VFS
        grep -Eq "^[[:space:]]*NUM_OF_VFS[[:space:]]+$expected[[:space:]]*$" "$output.out"
        ;;
    reset-nv) run mlxconfig -d "$client" --yes reset ;;
    set-nv) run mlxconfig -d "$client" --yes set "NUM_OF_VFS=${2:?expected VF count}" ;;
    set-sriov) run mlxconfig -d "$client" --yes set "SRIOV_EN=${2:?expected enable bit}" "NUM_OF_VFS=${3:?expected VF count}" ;;
    deny-nv) denied mlxconfig -d "$client" --yes set "NUM_OF_VFS=${2:-2}" ;;
    # Bypass mlxprivhost's CLI role check to prove server-side enforcement.
    deny-privilege) denied mlxconfig -d "$client" -f "$raw" --yes set_raw ;;
    *) echo 'Unknown MFT assertion.' >&2; exit 2 ;;
esac
