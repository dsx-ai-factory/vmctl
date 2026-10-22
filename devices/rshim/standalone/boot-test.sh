#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
readonly fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly stack="$fixture/boot.yaml"
readonly artifacts=${1:?usage: boot-test.sh artifacts pinned-rshim-binary official-bfb}
readonly release_binary=${2:?released rshim binary required}
readonly bfb=${3:?official BFB required}
mkdir -p "$artifacts"
cleanup() {
    local status=$?
    trap - EXIT
    for target in rshim-host rshim-dpu; do
        if ! vm logs "$target" >"$artifacts/$target-serial.log" 2>&1; then echo "Could not collect $target serial log." >&2; fi
        if vm inspect "$target" >"$artifacts/$target.json" 2>&1; then
            if ! python3 - "$artifacts/$target.json" "$artifacts/$target-qemu.log" <<'PY'
import json, pathlib, shutil, sys
m=json.loads(pathlib.Path(sys.argv[1]).read_text())
if m.get('runtime'):
    shutil.copyfile(m['runtime']['log_path'],sys.argv[2])
PY
            then echo "Could not collect $target native log." >&2; fi
        fi
    done
    if ! vm cp rshim-host:/tmp/rshim-boot-console.txt "$artifacts/console.txt"; then echo 'Could not collect RShim console.' >&2; fi
    if ! vm shell rshim-host -- sudo journalctl -u rshim-discovery --no-pager >"$artifacts/daemon.log" 2>&1; then echo 'Could not collect daemon journal.' >&2; fi
    if ! vm stack down --force -f "$stack"; then status=1; fi
    exit "$status"
}
trap cleanup EXIT
vm stack up -f "$stack"
vm cp "$release_binary" rshim-host:/tmp/rshim-release
vm cp "$fixture/prepare-release.sh" rshim-host:/tmp/rshim-prepare.sh
vm shell rshim-host -- sudo bash /tmp/rshim-prepare.sh >"$artifacts/prepare.log" 2>&1
vm cp "$bfb" rshim-host:/tmp/official.bfb
vm cp "$fixture/boot.py" rshim-host:/tmp/rshim-boot.py
vm shell rshim-host -- sudo timeout 2400 python3 /tmp/rshim-boot.py /tmp/official.bfb >"$artifacts/boot.log" 2>&1
printf 'OFFICIAL_BFB_KERNEL_AND_INITRAMFS_BOOT_PASSED\n'
