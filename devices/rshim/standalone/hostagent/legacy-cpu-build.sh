#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run inside the disposable management guest. This builds only linux-user;
# all VM lifecycle and image operations remain owned by vm.
set -euo pipefail
patch_file=${1:?usage: legacy-cpu-build.sh patch-file output-directory}
output=${2:?usage: legacy-cpu-build.sh patch-file output-directory}
[[ $(uname -m) == aarch64 ]]
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y --no-install-recommends build-essential curl xz-utils patch \
    python3 python3-venv ninja-build meson libglib2.0-dev libpcre2-dev zlib1g-dev libffi-dev
install -d -m 0755 "$output"
output=$(realpath "$output")
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
curl -fL --retry 3 https://download.qemu.org/qemu-10.2.4.tar.xz -o "$work/source.tar.xz"
printf '%s  %s\n' 821b545b92f165e57dddccac5077d76d4d436a226595b8813ad59306bbfd0746 \
    "$work/source.tar.xz" | sha256sum -c
tar -xJf "$work/source.tar.xz" -C "$work"
mkdir "$work/build"
cd "$work/build"
../qemu-10.2.4/configure --target-list=x86_64-linux-user --static \
    --disable-system --disable-tools --disable-docs --disable-guest-agent \
    --disable-plugins --disable-werror --disable-download --disable-pie
ninja -j4 qemu-x86_64
install -m 0755 qemu-x86_64 "$output/unfixed"
patch -d "$work/qemu-10.2.4" -p1 <"$patch_file"
ninja -j4 qemu-x86_64
install -m 0755 qemu-x86_64 "$output/fixed"
cd "$output"
sha256sum unfixed fixed >SHA256SUMS
