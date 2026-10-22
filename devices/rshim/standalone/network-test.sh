#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
readonly fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly stack="$fixture/network.yaml"
readonly artifacts=${1:?usage: network-test.sh /path/to/artifacts}
readonly release_binary=${2:-}
mkdir -p "$artifacts"
cleanup() {
    local status=$?
    trap - EXIT
    if ! vm shell rshim-host -- sudo journalctl -u rshim-discovery --no-pager >"$artifacts/daemon.log" 2>&1; then echo 'Could not collect daemon journal.' >&2; fi
    if vm inspect rshim-host >"$artifacts/host.json"; then
        if ! python3 - "$artifacts/host.json" "$artifacts/qemu.log" <<'PY'
import json, pathlib, shutil, sys
m = json.loads(pathlib.Path(sys.argv[1]).read_text())
shutil.copyfile(m["runtime"]["log_path"], sys.argv[2])
PY
        then echo 'Could not collect native log.' >&2; fi
    fi
    if ! vm stack down --force -f "$stack"; then status=1; fi
    exit "$status"
}
trap cleanup EXIT
vm stack up -f "$stack"
subnet=100
for letter in a b; do
    vm shell "rshim-dpu-$letter" -- sudo env RSHIM_SUBNET="$subnet" bash -se <<'GUEST'
set -euo pipefail
for p in /sys/class/net/*; do
    if [[ $(cat "$p/address") == 02:00:00:00:00:01 ]]; then
        nic=${p##*/}
        ip link set "$nic" down
        ip link set "$nic" name tmfifo_net0
    fi
done
ip addr flush dev tmfifo_net0
ip addr add "192.168.$RSHIM_SUBNET.2/30" dev tmfifo_net0
ip -6 addr add fe80::2/64 dev tmfifo_net0
ip link set tmfifo_net0 up
GUEST
    subnet=$((subnet + 1))
done
if [[ -n $release_binary ]]; then
    vm cp "$release_binary" rshim-host:/tmp/rshim-release
    vm cp "$fixture/prepare-release.sh" rshim-host:/tmp/rshim-prepare.sh
else
    vm cp "$fixture/prepare.sh" rshim-host:/tmp/rshim-prepare.sh
fi
vm shell rshim-host -- sudo bash /tmp/rshim-prepare.sh >"$artifacts/prepare.log" 2>&1
vm shell rshim-host -- sudo bash -se >"$artifacts/host-ping.log" <<'GUEST'
set -euo pipefail
for i in 0 1; do
    for attempt in $(seq 1 90); do
        [[ -e /sys/class/net/tmfifo_net$i ]] && break
        sleep 1
    done
    ip link set "tmfifo_net$i" up
    ip addr add "192.168.$((100+i)).1/30" dev "tmfifo_net$i"
    ip -6 addr add fe80::1/64 dev "tmfifo_net$i"
    ping -I "tmfifo_net$i" -c 5 -W 3 "192.168.$((100+i)).2"
    ping -I "tmfifo_net$i" -s 1472 -M do -c 5 -W 3 "192.168.$((100+i)).2"
    ping -6 -I "tmfifo_net$i" -c 5 -W 3 "fe80::2%tmfifo_net$i"
    cat "/dev/rshim$i/misc"
done
GUEST
subnet=100
for letter in a b; do
    vm shell "rshim-dpu-$letter" -- ping -I tmfifo_net0 -c 5 -W 3 "192.168.$subnet.1" >"$artifacts/dpu-$letter-ping.log"
    subnet=$((subnet + 1))
done
vm shell rshim-host -- sudo systemctl restart rshim-discovery
vm shell rshim-host -- sudo bash -se >"$artifacts/restart-ping.log" <<'GUEST'
set -euo pipefail
for i in 0 1; do
    for attempt in $(seq 1 90); do
        [[ -e /sys/class/net/tmfifo_net$i ]] && break
        sleep 1
    done
    ip link set "tmfifo_net$i" up
    ip addr replace "192.168.$((100+i)).1/30" dev "tmfifo_net$i"
    ping -I "tmfifo_net$i" -c 5 -W 3 "192.168.$((100+i)).2"
done
GUEST
printf 'RSHIM_BIDIRECTIONAL_IPV4_IPV6_MTU_AND_DAEMON_RESTART_PASSED\n'
