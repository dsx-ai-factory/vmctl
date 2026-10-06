#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Probe real MFT against the client PF. Every failed operation fails the probe;
# continue collecting independent failures so the hardware gap is inspectable.
set -euo pipefail
client=''
for path in /sys/bus/pci/devices/*; do
    if [[ $(cat "$path/vendor") == 0x15b3 && $(cat "$path/device") == 0xa2dc ]]; then
        [[ -z $client ]] || { echo 'Multiple client PFs.' >&2; exit 1; }
        client=${path##*/}
    fi
done
[[ -n $client ]] || { echo 'Client PF is missing.' >&2; exit 1; }
printf 'MFT client PCI address: %s\n' "$client"
uname -r
dpkg-query -W mft
lspci -nnk -s "$client"
failure=0
sequence=0
install -d -m 0755 /var/tmp/mft-traces
probe() {
    local result
    sequence=$((sequence + 1))
    printf '\nMFT command:'
    printf ' %q' "$@"
    printf '\n'
    if timeout 20s strace -f -qq -s 128 -e trace=openat,pread64,pwrite64,mmap,ioctl \
        -o "/var/tmp/mft-traces/$sequence-$1.log" "$@" > "/var/tmp/mft-traces/$sequence-$1.out" 2>&1; then
        result=0
    else
        result=$?
        failure=1
    fi
    cat "/var/tmp/mft-traces/$sequence-$1.out"
    printf 'MFT command exit: %d\n' "$result"
    if [[ $1 == mcra && $(cat "/var/tmp/mft-traces/$sequence-$1.out") != 0x00000214 ]]; then
        echo 'Expected BlueField-2 hardware identity 0x00000214.' >&2
        failure=1
    fi
}
probe flint -d "$client" q full
probe mcra "$client" 0xf0014.0:16
probe mlxreg -d "$client" --reg_name MNVGC --get
probe mlxreg -d "$client" --reg_name MMHI --get
probe mlxprivhost -d "$client" query
probe mlxconfig -d "$client" query INTERNAL_CPU_MODEL NUM_OF_VFS
if [[ $failure == 0 ]]; then
    printf 'MLX5_OFFICIAL_MFT_QUERIES_PASSED\n'
fi
exit "$failure"
