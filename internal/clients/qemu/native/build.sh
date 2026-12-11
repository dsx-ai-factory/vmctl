#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
set -euo pipefail

# Compile only. Launch the result exclusively through vm in a disposable test VM.
# QEMU release tarballs include the subprojects; this script never invokes Git.
if [[ $# != 2 ]]; then
    echo 'usage: build.sh QEMU-11.1.0-SOURCE INSTALL-PREFIX' >&2
    exit 2
fi
source_dir=$(realpath "$1")
prefix=$(realpath -m "$2")
device_dir=$(cd -- "$(dirname -- "$0")" && pwd)
[[ $(cat "$source_dir/VERSION") == 11.1.0 ]] || { echo 'expected QEMU 11.1.0 release source' >&2; exit 1; }
[[ ! -e $source_dir/.git ]] || { echo 'use a release tarball without Git metadata' >&2; exit 1; }
python3 "$device_dir/prepare-ast2600-i2c.py" "$source_dir"
python3 "$device_dir/prepare-ast2600-dma.py" "$source_dir"
python3 "$device_dir/prepare-arm.py" "$source_dir"
cp "$device_dir/vmctl-pci.c" "$source_dir/hw/misc/vmctl-pci.c"
# prepare.sh always extracts a fresh, pinned QEMU release archive.
printf "\nsystem_ss.add(when: 'CONFIG_PCI', if_true: files('vmctl-pci.c'))\n" >> "$source_dir/hw/misc/meson.build"
# AArch64 virt does not select QEMU's IPMI devices; x86 machines already do.
# Build ipmi-bmc-sim and pci-ipmi-kcs so a VM can expose an in-band BMC.
printf 'CONFIG_PCI_IPMI_KCS=y\n' >> "$source_dir/configs/devices/aarch64-softmmu/default.mak"
mkdir -p "$source_dir/build-vmctl"
cd "$source_dir/build-vmctl"
../configure --prefix="$prefix" --target-list=x86_64-softmmu,aarch64-softmmu \
    --disable-docs --disable-werror \
    --enable-usb-redir --disable-download --disable-gtk --disable-sdl --disable-vnc
ninja -j "${VMCTL_QEMU_JOBS:-4}"
ninja install
