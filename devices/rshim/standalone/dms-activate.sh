#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run only inside the disposable host guest after dms-probe stages official.bfb.
# This diagnoses activation; it does not assert HostAgent or DPU readiness.
set -euo pipefail
login_check=
cleanup() {
    local status=$?
    trap - EXIT
    if [[ -n $login_check ]]; then
        if kill -0 "$login_check" 2>/dev/null; then
            if ! kill -TERM "$login_check"; then echo 'Could not stop installed-OS console check.' >&2; status=1; fi
        fi
        local login_status=0
        wait "$login_check" || login_status=$?
        if [[ $login_status != 0 && $login_status != 143 ]]; then
            echo "Installed-OS console check exited with status $login_status." >&2
            status=1
        fi
    fi
    exit "$status"
}
trap cleanup EXIT
docker exec -i rshim-dms-probe sh -c 'cat > /tmp/probe.cfg' </tmp/rshim-virtio-install.cfg
timeout 60 docker exec rshim-dms-probe /opt/mellanox/doca/services/dms/dmsc \
    --insecure --address 127.0.0.1:9339 --target 0000:08:00 \
    os install --pkg /tmp/probe.cfg --version probe.cfg
console=$(python3 - <<'PY'
import pathlib, re
matches = []
for misc in pathlib.Path('/dev').glob('rshim[0-9]*/misc'):
    match = re.search(r'^DEV_NAME\s+pcie-([0-9a-f:.]+)', misc.read_text(), re.MULTILINE)
    if match and match[1] == '0000:08:00.2':
        matches.append(misc.parent / 'console')
if len(matches) != 1:
    raise RuntimeError(f'expected one console for PCI 0000:08:00.2, found {matches}')
print(matches[0])
PY
)
printf 'DMS_ACTIVATION_CONSOLE=%s\n' "$console"
python3 /tmp/rshim-activation-console.py "$console" >/tmp/rshim-activation-login.log 2>&1 &
login_check=$!
status=0
timeout 2100 docker exec rshim-dms-probe /opt/mellanox/doca/services/dms/dmsc \
    --insecure --address 127.0.0.1:9339 --target 0000:08:00 \
    os activate --version 'official.bfb;probe.cfg' --no-reboot || status=$?
printf 'DMS_ACTIVATION_CLIENT_EXIT_STATUS=%s\n' "$status"
if [[ $status != 0 ]]; then exit "$status"; fi
# A zero client exit is not evidence of provisioning. Independently verify the
# disk boot and authenticated login, and preserve the server result as well.
login_status=0
wait "$login_check" || login_status=$?
login_check=
cat /tmp/rshim-activation-login.log
if [[ $login_status != 0 ]]; then exit "$login_status"; fi
docker logs rshim-dms-probe
