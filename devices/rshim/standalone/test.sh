#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
readonly fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
topology_args=()
case ${RSHIM_TOPOLOGY:-plain} in
    plain) readonly stack="$fixture/vm.yaml" ;;
    siblings) readonly stack="$fixture/siblings.yaml"; topology_args=(--siblings) ;;
    *) echo 'RSHIM_TOPOLOGY must be plain or siblings.' >&2; exit 2 ;;
esac
readonly artifacts=${1:?usage: test.sh /path/to/artifacts [pinned-release-rshim-binary]}
readonly release_binary=${2:-}
command -v vm >/dev/null
mkdir -p "$artifacts"

cleanup() {
    local status=$?
    trap - EXIT
    if ! vm shell rshim-host -- sudo journalctl -u rshim-discovery --no-pager >"$artifacts/daemon.log" 2>&1; then
        echo 'Could not collect the guest daemon journal.' >&2
    fi
    if ! vm inspect rshim-host >"$artifacts/host.json" 2>&1; then
        echo 'Could not inspect the discovery host.' >&2
    elif ! python3 - "$artifacts/host.json" "$artifacts/qemu.log" <<'PY'
import json, pathlib, shutil, sys
machine = json.loads(pathlib.Path(sys.argv[1]).read_text())
shutil.copyfile(machine["runtime"]["log_path"], sys.argv[2])
PY
    then
        echo 'Could not collect the native frontend diagnostic log.' >&2
    fi
    if ! vm logs rshim-host >"$artifacts/serial.log" 2>&1; then
        echo 'Could not collect the discovery host serial log.' >&2
    fi
    if ! vm stack down --force -f "$stack"; then
        echo 'RShim discovery stack cleanup failed.' >&2
        status=1
    fi
    exit "$status"
}
trap cleanup EXIT

vm stack up -f "$stack"
if [[ ${#topology_args[@]} -gt 0 ]]; then
    vm cp "$fixture/pci-layout.py" rshim-host:/tmp/rshim-pci-layout.py
    vm shell rshim-host -- sudo python3 /tmp/rshim-pci-layout.py >"$artifacts/pci-layout.json"
fi
vm cp "$fixture/prepare.sh" rshim-host:/tmp/rshim-prepare.sh
vm cp "$fixture/discovery.py" rshim-host:/tmp/rshim-discovery.py
vm shell rshim-host -- sudo bash /tmp/rshim-prepare.sh >"$artifacts/prepare.log" 2>&1
vm shell rshim-host -- sudo timeout 90 python3 /tmp/rshim-discovery.py write "${topology_args[@]}" >"$artifacts/before.json"
vm shell rshim-host -- sudo systemctl restart rshim-discovery
vm shell rshim-host -- sudo timeout 90 python3 /tmp/rshim-discovery.py verify "${topology_args[@]}" >"$artifacts/after.json"
printf 'RSHIM_DISCOVERY_AND_DAEMON_RESTART_PASSED\n'

if [[ -n $release_binary ]]; then
    vm cp "$release_binary" rshim-host:/tmp/rshim-release
    vm shell rshim-host -- sudo env DEBIAN_FRONTEND=noninteractive \
        apt-get install -y --no-install-recommends libfuse2t64 >"$artifacts/release-prepare.log" 2>&1
    vm shell rshim-host -- sudo bash -se <<'GUEST'
# Exact binary from the pinned linux/arm64 DPF 26.4 hostdriver image.
echo '2ec91c4af610bbdf35cf204690ad0120ce85a46f4c443923a1d9a227c9768a03  /tmp/rshim-release' | sha256sum --check
install -m 0755 /tmp/rshim-release /usr/local/sbin/rshim-release
install -d /etc/systemd/system/rshim-discovery.service.d
cat >/etc/systemd/system/rshim-discovery.service.d/release.conf <<'UNIT'
[Service]
ExecStart=
ExecStart=/usr/local/sbin/rshim-release --force --foreground
UNIT
systemctl daemon-reload
systemctl restart rshim-discovery
GUEST
    vm shell rshim-host -- sudo timeout 90 python3 /tmp/rshim-discovery.py verify "${topology_args[@]}" >"$artifacts/release-before.json"
    vm shell rshim-host -- sudo systemctl restart rshim-discovery
    vm shell rshim-host -- sudo timeout 90 python3 /tmp/rshim-discovery.py verify "${topology_args[@]}" >"$artifacts/release-after.json"
    printf 'RSHIM_DPF_26_4_BINARY_DISCOVERY_AND_DAEMON_RESTART_PASSED\n'
fi
