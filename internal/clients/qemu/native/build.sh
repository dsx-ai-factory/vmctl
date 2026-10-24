#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

# Compile only. Launch the result exclusively through vm in a disposable test VM.
# QEMU release tarballs include the subprojects; this script never invokes Git.
if [[ $# != 2 ]]; then
    echo 'usage: build.sh QEMU-10.2.4-SOURCE INSTALL-PREFIX' >&2
    exit 2
fi
source_dir=$(realpath "$1")
prefix=$(realpath -m "$2")
device_dir=$(cd -- "$(dirname -- "$0")" && pwd)
[[ $(cat "$source_dir/VERSION") == 10.2.4 ]] || { echo 'expected QEMU 10.2.4 release source' >&2; exit 1; }
[[ ! -e $source_dir/.git ]] || { echo 'use a release tarball without Git metadata' >&2; exit 1; }
cp "$device_dir/vmctl-pci.c" "$source_dir/hw/misc/vmctl-pci.c"
if ! grep -q 'vmctl-pci.c' "$source_dir/hw/misc/meson.build"; then
    printf "\nsystem_ss.add(when: 'CONFIG_PCI', if_true: files('vmctl-pci.c'))\n" >> "$source_dir/hw/misc/meson.build"
fi
mkdir -p "$source_dir/build-vmctl"
cd "$source_dir/build-vmctl"
../configure --prefix="$prefix" --target-list=x86_64-softmmu,aarch64-softmmu \
    --disable-docs --disable-werror \
    --disable-download --disable-gtk --disable-sdl --disable-vnc
ninja -j "${VMCTL_QEMU_JOBS:-4}"
ninja install
