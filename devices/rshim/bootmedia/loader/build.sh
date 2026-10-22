#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
readonly source_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
for tool in clang lld-link; do
    if ! command -v "$tool" >/dev/null; then
        echo "RShim EFI loader build requires $tool." >&2
        echo '  hint: install Clang and LLD, then retry just build-rshim-assets' >&2
        exit 1
    fi
done
mkdir -p "$source_dir/build"
readonly staging=$(mktemp -d "$source_dir/build/.loader.XXXXXX")
trap 'rm -rf -- "$staging"' EXIT
clang --target=aarch64-pc-windows-msvc -std=c11 -Os -Wall -Wextra -Werror \
    -ffreestanding -fno-builtin -fno-stack-protector \
    -c "$source_dir/main.c" -o "$staging/loader.obj"
lld-link /subsystem:efi_application /entry:efi_main /nodefaultlib \
    /machine:arm64 /timestamp:0 "/out:$staging/bootaa64.efi" "$staging/loader.obj"
mv -- "$staging/bootaa64.efi" "$source_dir/build/bootaa64.efi"
