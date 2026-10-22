#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run inside the disposable management guest before installing the operator.
set -euo pipefail
build=${1:?usage: legacy-cpu-test.sh translator-build-directory}
cd "$build"
sha256sum -c SHA256SUMS
image=nvcr.io/nvidia/doca/hostdriver@sha256:d5248d05b4ec38c4ece2010e01a3dd1808a2fbfa11d83e514f96af7acdeba93f
ctr -n rshim-cpu-test images pull --platform linux/amd64 "$image"
select_translator() {
    install -m 0755 "$build/$1" /usr/local/libexec/rshim-qemu-x86_64
    systemctl restart systemd-binfmt
}
trap 'select_translator fixed' EXIT
umask 077
mkdir -p results
probe='import ctypes
libc = ctypes.CDLL(None)
libc.mmap.restype = ctypes.c_void_p
libc.mmap.argtypes = [ctypes.c_void_p, ctypes.c_size_t, ctypes.c_int, ctypes.c_int, ctypes.c_int, ctypes.c_long]
for _ in range(32):
    address = libc.mmap(None, 4096, 3, 0x22, -1, 0)
    assert address is not None and address < (1 << 47), f"x86 default mmap outside 47-bit window: {address:#x}"
print("32 anonymous x86 mappings stayed in the default address window")'
select_translator unfixed
if ctr -n rshim-cpu-test run --rm "$image" rshim-mmap-before /usr/bin/python3 -c "$probe" >results/unfixed.log 2>&1; then
    echo 'The unmodified translator did not reproduce the address-window regression.' >&2
    exit 1
fi
grep -F 'x86 default mmap outside 47-bit window:' results/unfixed.log
select_translator fixed
ctr -n rshim-cpu-test run --rm "$image" rshim-mmap-after /usr/bin/python3 -c "$probe" >results/fixed.log 2>&1
cat results/fixed.log
for attempt in $(seq 1 30); do
    timeout 60 ctr -n rshim-cpu-test run --rm "$image" "rshim-old-agent-$attempt" \
        /bin/bash -c 'exec /hostagent --help' >"results/hostagent-$attempt.log" 2>&1
done
printf 'Unchanged v25.10.1 HostAgent started successfully 30 times.\n'
