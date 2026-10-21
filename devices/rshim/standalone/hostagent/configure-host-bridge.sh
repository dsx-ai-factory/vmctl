#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run in a disposable host VM through vm shell (which uses vsock).
set -euo pipefail
umask 077
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
python3 "$fixture/host-bridge.py"
umask 022
netplan apply
python3 - <<'PY'
import json, subprocess, time
for attempt in range(45):
    routes=json.loads(subprocess.check_output(['ip','-j','route','show','default']))
    if any(r['dev']=='br-dpu' for r in routes):
        break
    time.sleep(1)
else:
    raise RuntimeError(f'br-dpu did not acquire its default route: {routes}')
PY
status=$(curl --interface br-dpu --silent --show-error --max-time 30 --output /dev/null --write-out '%{http_code}' https://registry.k8s.io/v2/)
case "$status" in
    200|401) ;; # A registry's authentication challenge also proves TLS/egress.
    *) printf 'Registry egress probe returned HTTP %s; expected 200 or 401.\n' "$status" >&2; exit 1 ;;
esac
echo 'Host bridge has a working egress route.'
