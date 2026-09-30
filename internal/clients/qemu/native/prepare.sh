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
    https://download.qemu.org/qemu-10.2.4.tar.xz
printf '%s  %s\n' \
    821b545b92f165e57dddccac5077d76d4d436a226595b8813ad59306bbfd0746 \
    "$work/qemu.tar.xz" | sha256sum --check --status
tar -xJf "$work/qemu.tar.xz" -C "$work"
bash "$script_dir/build.sh" "$work/qemu-10.2.4" "$prefix"
printf 'Native QEMU build prepared for %s.\n' "$prefix"
