#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run with vm matching the active daemon. Owns and cleans up both fixture VMs.
set -euo pipefail
readonly fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly stack="$fixture/dma.yaml"
readonly artifacts=${1:?usage: dma-test.sh artifacts official-bfb}
readonly bfb=${2:?official BFB required}
[[ ! -e $artifacts ]] || { echo "Artifact directory already exists: $artifacts" >&2; exit 2; }
mkdir -p -- "$artifacts"
readonly staging=$(mktemp -d)
started=false
cleanup() {
    local status=$?
    trap - EXIT
    if [[ $started == true ]]; then
        for target in rshim-host rshim-dpu; do
            if ! vm logs "$target" >"$artifacts/$target-serial.log" 2>&1; then
                echo "Could not collect $target serial log." >&2
            fi
            if ! vm inspect "$target" >"$artifacts/$target.json" 2>&1; then
                echo "Could not inspect $target." >&2
            fi
        done
        if ! vm shell rshim-host -- sudo bash -s >"$artifacts/pci.log" 2>&1 <<'GUEST'
set -euo pipefail
python3 - <<'PY'
from pathlib import Path
device = Path('/sys/bus/pci/devices/0000:08:00.0')
print('driver:', (device / 'driver').resolve())
group = (device / 'iommu_group').resolve()
print('iommu_group:', group)
if group.is_dir():
    print('group_devices:', sorted(p.name for p in (group / 'devices').iterdir()))
with (device / 'config').open('rb') as stream:
    config = stream.read(256)
for offset in range(0, len(config), 16):
    print(f'{offset:02x}: {config[offset:offset + 16].hex(" ")}')
PY
systemctl show rshim-dma-test --property=LimitMEMLOCK --property=ExecMainStatus
GUEST
        then
            echo 'Could not collect RShim PCI diagnostics.' >&2
        fi
        if ! vm shell rshim-host -- sudo systemctl stop rshim-dma-test; then
            echo 'Could not stop the RShim test daemon before collecting its journal.' >&2
        fi
        if ! vm shell rshim-host -- sudo journalctl -u rshim-dma-test --no-pager >"$artifacts/daemon.log" 2>&1; then
            echo 'Could not collect RShim daemon journal.' >&2
        fi
        if ! vm stack down --force -f "$stack"; then status=1; fi
    fi
    rm -rf -- "$staging"
    exit "$status"
}
trap cleanup EXIT

# The guest helper is a self-contained source build; compilation happens in
# the disposable guest and never installs software on the development host.
tar -C "$fixture/../guest" -czf "$staging/guest.tar.gz" .
started=true
vm stack up -f "$stack"
vm cp "$staging/guest.tar.gz" rshim-host:/tmp/rshim-guest.tar.gz
vm shell rshim-host -- sudo bash -s >"$artifacts/prepare.log" 2>&1 <<'GUEST'
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
apt-get -o DPkg::Lock::Timeout=180 update
apt-get -o DPkg::Lock::Timeout=180 install -y --no-install-recommends \
    build-essential autoconf automake pkg-config libpci-dev libusb-1.0-0-dev \
    libfuse3-dev libudev-dev libcap-dev zlib1g-dev ca-certificates curl patch python3
if ! modprobe cuse; then
    apt-get -o DPkg::Lock::Timeout=180 install -y --no-install-recommends "linux-modules-extra-$(uname -r)"
    modprobe cuse
fi
modprobe tun
modprobe vfio-pci
test -n "$(ls -A /sys/class/iommu)"
mkdir /tmp/rshim-guest
tar -xzf /tmp/rshim-guest.tar.gz -C /tmp/rshim-guest
bash /tmp/rshim-guest/build.sh --prefix /usr/local --destdir /
cat >/etc/systemd/system/rshim-dma-test.service <<'UNIT'
[Unit]
Description=RShim DMA acceptance daemon
[Service]
EnvironmentFile=/etc/rshim-dma-test.env
ExecStart=/usr/bin/stdbuf -oL -eL /usr/local/sbin/rshim --force --foreground --backend pcie
TimeoutStopSec=20
UNIT
systemctl daemon-reload
GUEST
vm cp "$bfb" rshim-host:/tmp/official.bfb
vm cp "$fixture/boot.py" rshim-host:/tmp/rshim-boot.py

# Exercise the feature first so setup regressions fail before the slow baseline.
for mode in dma fifo; do
    setting=off
    [[ $mode != dma ]] || setting=required
    vm shell rshim-host -- sudo bash -s -- "$setting" <<'GUEST'
set -euo pipefail
systemctl stop rshim-dma-test
printf 'RSHIM_VMCTL_DMA=%s\n' "$1" >/etc/rshim-dma-test.env
systemctl start rshim-dma-test
GUEST
    vm shell rshim-host -- sudo timeout 2400 python3 /tmp/rshim-boot.py /tmp/official.bfb \
        >"$artifacts/$mode-boot.log" 2>&1
    # Save just this invocation: repeated runs cannot accidentally supply the
    # activation or byte count from an earlier successful DMA transfer.
    vm shell rshim-host -- sudo bash -s >"$artifacts/$mode-daemon.log" <<'GUEST'
set -euo pipefail
invocation=$(systemctl show rshim-dma-test --property=InvocationID --value)
test -n "$invocation"
journalctl "_SYSTEMD_INVOCATION_ID=$invocation" --no-pager
GUEST
    vm cp rshim-host:/tmp/rshim-boot-console.txt "$artifacts/$mode-console.txt"
done
python3 "$fixture/dma-report.py" "$artifacts" | tee "$artifacts/result.json"
printf 'RSHIM_DMA_BFB_TRANSFER_AND_BOOT_PASSED\n'
