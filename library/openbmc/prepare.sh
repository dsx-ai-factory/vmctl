#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
# Usage: prepare.sh WORK_DIRECTORY VMCTL_CORE_DIRECTORY
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
core=$(realpath "${2:?supply the compatible vmctl core source directory}")
work=$(realpath -m "${1:?supply an isolated build directory}")
mkdir -p "$work"
revision=da6ef3c762ca94a5b36e39e2f8295822752eac6e
cd "$work"
if [[ ! -f openbmc.tar.gz ]]; then
    curl --fail --location --retry 3 -o openbmc.tar.gz.partial "https://codeload.github.com/openbmc/openbmc/tar.gz/$revision"
    mv openbmc.tar.gz.partial openbmc.tar.gz
fi
echo '9f5f6c612db1280e1d804386cdfd17d233270822176ea08a644a7cdfbfc49e67  openbmc.tar.gz' | sha256sum -c -
if [[ ! -d "openbmc-$revision" ]]; then
    tar -xzf openbmc.tar.gz
fi
# Assemble matching Go import paths without altering either source tree.
stage=$(mktemp -d "$work/.shim.XXXXXX")
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage/internal" "$stage/pkg" "$stage/library/bmc/shims"
cp "$core"/go.{mod,sum} "$stage/"
cp -r "$core"/internal/{diagnostic,vsock} "$stage/internal/"
cp -r "$core/pkg/device" "$stage/pkg/"
cp -r "$core/library/bmc/shims/virsh" "$stage/library/bmc/shims/"
(cd "$stage" && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -o "$work/vm-bmc-virsh" ./library/bmc/shims/virsh/cmd/vm-bmc-virsh)
rsync -a --exclude=__pycache__ "$here/meta-vmctl/" "$work/meta-vmctl/"
cp "$here/build.sh" "$work/"
