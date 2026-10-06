#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

directory=$(cd -- "$(dirname -- "$0")" && pwd)
revision=6262f1081fe185564e8ec8365a1d23597ec6e6f5
archive_sha=45c95080cb42b4d8e4c29fca353bd7abdb506066c788f6a036d5c5840c42e890
url="https://codeload.github.com/ipxe/ipxe/tar.gz/$revision"
rom_directory="$directory/../../internal/optionrom/rom"
work=${IPXE_BUILD_DIR:-"$directory/.work"}
mkdir -p "$work" "$rom_directory"
if [[ ! -f "$work/ipxe.tar.gz" ]]; then
    curl --fail --location --retry 3 "$url" --output "$work/ipxe.tar.gz"
fi
printf '%s  %s\n' "$archive_sha" "$work/ipxe.tar.gz" | sha256sum --check --status
driver_patch="$directory/patches/0001-golan-preserve-probed-driver.patch"
patch_sha=$(sha256sum "$driver_patch" | cut -d ' ' -f 1)
source_dir="$work/ipxe-$revision-$patch_sha"
if [[ ! -d "$source_dir" ]]; then
    staging=$(mktemp -d "$work/.ipxe-patched.XXXXXX")
    trap 'rm -rf -- "$staging"' EXIT
    tar -xzf "$work/ipxe.tar.gz" --strip-components=1 -C "$staging"
    patch --batch --forward -p1 -d "$staging" < "$driver_patch"
    mv "$staging" "$source_dir"
    trap - EXIT
fi
python3 "$directory/test-driver-dispatch.py" "$source_dir/src/drivers/infiniband/golan.c"
cross=${CROSS:-}
if [[ $(uname -m) != aarch64 && -z $cross ]]; then cross=aarch64-linux-gnu-; fi
make -C "$source_dir/src" -j "${IPXE_JOBS:-2}" \
    CROSS="$cross" bin-arm64-efi/15b3a2dc.efirom \
    CONFIG=qemu DEBUG="${IPXE_DEBUG:-}" VERSION="mlx5-rom-${revision:0:12}"
install -m 0644 "$source_dir/src/bin-arm64-efi/15b3a2dc.efirom" "$rom_directory/15b3a2dc.efirom"
install -m 0644 "$source_dir/COPYING" "$rom_directory/COPYING.ipxe"
python3 - "$rom_directory" "$url" "$revision" "$archive_sha" "${IPXE_DEBUG:-}" "$patch_sha" <<'PY'
import hashlib, json, pathlib, sys
root = pathlib.Path(sys.argv[1])
data = (root / '15b3a2dc.efirom').read_bytes()
(root / 'SOURCE.json').write_text(json.dumps(dict(
    project='iPXE', source_url=sys.argv[2], revision=sys.argv[3],
    archive_sha256=sys.argv[4], debug=sys.argv[5],
    patches=[dict(name='0001-golan-preserve-probed-driver.patch', sha256=sys.argv[6])],
    target='bin-arm64-efi/15b3a2dc.efirom', config='qemu',
    rom_sha256=hashlib.sha256(data).hexdigest(),
    rom_bytes=len(data)), indent=2) + '\n')
PY
printf 'Built driver-only ARM64 option ROM: %s\n' "$rom_directory/15b3a2dc.efirom"
