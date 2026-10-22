#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Caller owns the existing six-VM fixture and its unconditional cleanup.
set -euo pipefail
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
vm cp "$fixture/legacy-cpu-build.sh" rshim-dpf-management:/tmp/rshim-legacy-cpu-build.sh
vm cp "$fixture/x86-default-mmap-window.patch" rshim-dpf-management:/tmp/rshim-x86-mmap.patch
vm shell rshim-dpf-management -- sudo bash /tmp/rshim-legacy-cpu-build.sh \
    /tmp/rshim-x86-mmap.patch /var/lib/rshim-legacy-cpu
umask 077
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
vm cp rshim-dpf-management:/var/lib/rshim-legacy-cpu/fixed "$work/fixed"
for machine in management host-1 host-2; do
    vm cp "$work/fixed" "rshim-dpf-$machine:/tmp/rshim-legacy-cpu"
    vm cp "$fixture/legacy-cpu-install.sh" "rshim-dpf-$machine:/tmp/rshim-legacy-cpu-install.sh"
    vm shell "rshim-dpf-$machine" -- sudo bash /tmp/rshim-legacy-cpu-install.sh /tmp/rshim-legacy-cpu
done
vm cp "$fixture/legacy-cpu-test.sh" rshim-dpf-management:/tmp/rshim-legacy-cpu-test.sh
vm shell rshim-dpf-management -- sudo bash /tmp/rshim-legacy-cpu-test.sh /var/lib/rshim-legacy-cpu
