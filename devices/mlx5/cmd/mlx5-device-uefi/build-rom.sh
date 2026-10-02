#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

directory=$(cd -- "$(dirname -- "$0")" && pwd)
revision=6262f1081fe185564e8ec8365a1d23597ec6e6f5
archive_sha=45c95080cb42b4d8e4c29fca353bd7abdb506066c788f6a036d5c5840c42e890
url="https://codeload.github.com/ipxe/ipxe/tar.gz/$revision"
work=${IPXE_BUILD_DIR:-"$directory/.work"}
mkdir -p "$work" "$directory/rom"
if [[ ! -f "$work/ipxe.tar.gz" ]]; then
    curl --fail --location --retry 3 "$url" --output "$work/ipxe.tar.gz"
fi
printf '%s  %s\n' "$archive_sha" "$work/ipxe.tar.gz" | sha256sum --check --status
if [[ ! -d "$work/ipxe-$revision" ]]; then
    tar -xzf "$work/ipxe.tar.gz" -C "$work"
fi
cross=${CROSS:-}
if [[ $(uname -m) != aarch64 && -z $cross ]]; then cross=aarch64-linux-gnu-; fi
make -C "$work/ipxe-$revision/src" -j "${IPXE_JOBS:-2}" \
    CROSS="$cross" bin-arm64-efi/15b3a2d6.efirom \
    CONFIG=qemu DEBUG="${IPXE_DEBUG:-}" VERSION="mlx5-rom-${revision:0:12}"
install -m 0644 "$work/ipxe-$revision/src/bin-arm64-efi/15b3a2d6.efirom" "$directory/rom/15b3a2d6.efirom"
install -m 0644 "$work/ipxe-$revision/COPYING" "$directory/rom/COPYING.ipxe"
python3 - "$directory/rom" "$url" "$revision" "$archive_sha" "${IPXE_DEBUG:-}" <<'PY'
import hashlib, json, pathlib, sys
root = pathlib.Path(sys.argv[1])
data = (root / '15b3a2d6.efirom').read_bytes()
(root / 'SOURCE.json').write_text(json.dumps(dict(
    project='iPXE', source_url=sys.argv[2], revision=sys.argv[3],
    archive_sha256=sys.argv[4], debug=sys.argv[5],
    target='bin-arm64-efi/15b3a2d6.efirom', config='qemu',
    rom_sha256=hashlib.sha256(data).hexdigest(),
    rom_bytes=len(data)), indent=2) + '\n')
PY
printf 'Built driver-only ARM64 option ROM: %s\n' "$directory/rom/15b3a2d6.efirom"
