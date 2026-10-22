#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
readonly fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly stack="$fixture/vm.yaml"
readonly artifacts=${1:?usage: console-test.sh /path/to/artifacts}
readonly release_binary=${2:-}
mkdir -p "$artifacts"
cleanup() {
    local status=$?
    trap - EXIT
    for target in rshim-host rshim-dpu-a rshim-dpu-b; do
        if ! vm logs "$target" >"$artifacts/$target-serial.log" 2>&1; then
            echo "Could not collect $target serial log." >&2
        fi
        if vm inspect "$target" >"$artifacts/$target.json" 2>&1; then
            if ! python3 - "$artifacts/$target.json" "$artifacts/$target-qemu.log" <<'PY'
import json, pathlib, shutil, sys
m = json.loads(pathlib.Path(sys.argv[1]).read_text())
runtime = m.get('runtime')
if runtime:
    shutil.copyfile(runtime['log_path'], sys.argv[2])
PY
            then echo "Could not collect $target native log." >&2; fi
        fi
    done
    if ! vm shell rshim-host -- sudo journalctl -u rshim-discovery --no-pager >"$artifacts/daemon.log" 2>&1; then echo 'Could not collect daemon journal.' >&2; fi
    for i in 0 1; do
        if ! vm cp "rshim-host:/tmp/rshim-console-rshim$i.txt" "$artifacts/console-$i-transcript.txt"; then echo "Could not collect console $i transcript." >&2; fi
    done
    if ! vm cp rshim-host:/tmp/rshim-power-off.txt "$artifacts/power-off.txt"; then echo 'Could not collect power-off observation.' >&2; fi
    if ! vm stack down --force -f "$stack"; then status=1; fi
    exit "$status"
}
trap cleanup EXIT
vm stack up -f "$stack"
for target in rshim-dpu-a rshim-dpu-b; do
    printf '%s\n' "${target##*-}" | vm shell "$target" -- sudo tee /etc/rshim-board-identity
    vm shell "$target" -- sudo bash -se <<'GUEST'
useradd -m -s /bin/bash rshimdebug
echo 'rshimdebug:rshim-disposable-test' | chpasswd
printf '%s\n' 'rshimdebug ALL=(ALL) NOPASSWD: ALL' >/etc/sudoers.d/rshim-console-test
chmod 0440 /etc/sudoers.d/rshim-console-test
systemctl enable --now serial-getty@ttyAMA0.service
GUEST
done
if [[ -n $release_binary ]]; then
    vm cp "$release_binary" rshim-host:/tmp/rshim-release
    vm cp "$fixture/prepare-release.sh" rshim-host:/tmp/rshim-prepare.sh
else
    vm cp "$fixture/prepare.sh" rshim-host:/tmp/rshim-prepare.sh
fi
vm shell rshim-host -- sudo bash /tmp/rshim-prepare.sh >"$artifacts/prepare.log" 2>&1
vm cp "$fixture/console.py" rshim-host:/tmp/rshim-console.py
vm cp "$fixture/console_output.py" rshim-host:/tmp/console_output.py
vm shell rshim-host -- sudo timeout 480 python3 /tmp/rshim-console.py /dev/rshim0/console --identity a --disable-network --reboot --rshim-reset --shutdown >"$artifacts/console-0.json"
vm shell rshim-host -- sudo timeout 120 python3 /tmp/rshim-console.py /dev/rshim1/console --identity b >"$artifacts/console-1.json"
printf 'RSHIM_SERIAL_LOGIN_AND_REBOOT_PASSED\n'
