#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

# Build preparation only; never launch QEMU outside vm.
if [[ $# != 1 ]]; then
    echo 'usage: prepare.sh INSTALL-PREFIX' >&2
    exit 2
fi
prefix=$(realpath -m "$1")
script_dir=$(cd -- "$(dirname -- "$0")" && pwd)
work=$(mktemp -d)
cleanup() {
    local result=$?
    trap - EXIT
    if ! rm -rf -- "$work"; then
        echo "Could not remove native QEMU build directory: $work" >&2
        result=1
    fi
    exit "$result"
}
trap cleanup EXIT
curl --fail --location --retry 3 --output "$work/qemu.tar.xz" \
    https://download.qemu.org/qemu-9.2.4.tar.xz
printf '%s  %s\n' \
    f3cc1c4eabfdb288218ac3e33763dbe9e276d8bc890b867a2335d58de2ddd39a \
    "$work/qemu.tar.xz" | sha256sum --check --status
tar -xJf "$work/qemu.tar.xz" -C "$work"
bash "$script_dir/build.sh" "$work/qemu-9.2.4" "$prefix"
printf 'Native QEMU installed in %s; add its bin directory to the daemon PATH.\n' "$prefix"
