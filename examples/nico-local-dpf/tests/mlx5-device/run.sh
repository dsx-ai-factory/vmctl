#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Disposable device/OS integration test, independent of the NICo control plane.
set -euo pipefail
directory=$(cd -- "$(dirname -- "$0")" && pwd)
example=$(cd -- "$directory/../.." && pwd)
repo=$(cd -- "$example/../.." && pwd)
backend=$(realpath "${1:?compiled mlx5-dpf binary required}")
package=$(realpath "${2:?official ARM64 MFT 4.34.1-25 package required}")
ovs_packages=$(realpath "${3:?cached ARM64 OVS package directory required}")
adapters=$(realpath "${4:?directory containing flint, mlxconfig, mlxprivhost, and mlxfwreset adapters required}")
for tool in flint mlxconfig mlxprivhost mlxfwreset; do test -x "$adapters/$tool"; done
stack=$directory/vm.yaml
host=nico-mlx5-test-host
dpu=nico-mlx5-test-dpu
command -v vm >/dev/null
cleanup() {
    local status=$?
    trap - EXIT
    if (( status != 0 )); then
        if ! vm logs "$dpu"; then echo "Could not collect DPU console." >&2; fi
        if ! vm shell "$dpu" -- sudo journalctl -u nico-local-mlx5.service --no-pager -n 40; then
            echo 'Could not collect DPU backend diagnostics.' >&2
        fi
    fi
    if ! vm stack down --force -f "$stack"; then status=1; fi
    exit "$status"
}
trap cleanup EXIT
vm stack up -f "$stack"
stage() { vm shell "$1" -- sudo bash /var/tmp/mlx5-dpf-test "$2"; }
vm cp "$directory/guest.sh" "$dpu:/var/tmp/mlx5-dpf-test"
stage "$dpu" probe
for machine in "$host" "$dpu"; do
    vm cp "$package" "$machine:/tmp/mft.deb"
    vm cp "$repo/devices/mlx5/standalone/mft-install.sh" "$machine:/tmp/mft-install.sh"
    vm cp "$directory/guest.sh" "$machine:/var/tmp/mlx5-dpf-test"
    vm cp "$repo/devices/mlx5/standalone/traffic.py" "$machine:/var/tmp/mlx5-dpf-traffic.py"
    vm shell "$machine" -- sudo bash /tmp/mft-install.sh /tmp/mft.deb
done
for tool in flint mlxconfig mlxprivhost mlxfwreset; do
    vm cp "$adapters/$tool" "$dpu:/tmp/nico-local-$tool"
done
vm cp "$backend" "$dpu:/tmp/mlx5-dpf"
vm cp "$example/dpu/run-mlx5-dpf.sh" "$dpu:/tmp/run-mlx5-dpf"
vm cp "$example/dpu/nico-local-mlx5.service" "$dpu:/tmp/nico-local-mlx5.service"
vm cp "$ovs_packages" "$dpu:/tmp/ovs-debs"
vm shell "$dpu" -- sudo bash -ceu '
    install -m 0644 /tmp/ovs-debs/*.deb /var/cache/apt/archives/
    DEBIAN_FRONTEND=noninteractive apt-get -o DPkg::Lock::Timeout=120 --no-download install -y openvswitch-switch
    install -d /usr/local/libexec /usr/local/sbin /usr/local/bin /dev/mst
    install -m 0755 /tmp/nico-local-flint /usr/local/bin/flint
    for tool in mlxconfig mlxprivhost mlxfwreset; do
        install -m 0755 "/tmp/nico-local-$tool" "/usr/local/sbin/$tool"
    done
    printf "02:00:00:01:00:02\n" >/dev/mst/mt41692_pciconf0
    install -m 0755 /tmp/mlx5-dpf /usr/local/libexec/nico-local-mlx5-dpf
    install -m 0755 /tmp/run-mlx5-dpf /usr/local/libexec/run-mlx5-dpf
    install -m 0644 /tmp/nico-local-mlx5.service /etc/systemd/system/
    systemctl daemon-reload
    systemctl enable --now nico-local-mlx5.service
'
stage "$dpu" configure
stage "$dpu" pending
stage "$host" denied
vm stop "$host"
vm start "$host"
deadline=$((SECONDS+180))
until vm shell "$host" -- true; do [[ $SECONDS -lt $deadline ]]; sleep 2; done
stage "$dpu" active
stage "$host" host
deadline=$((SECONDS+60))
until vm shell "$dpu" -- test -e /sys/class/net/mlx5h16; do [[ $SECONDS -lt $deadline ]]; sleep 2; done
stage "$dpu" dpu
stage "$dpu" serve
stage "$host" traffic
vm shell "$dpu" -- sudo ovs-vsctl del-port br-vf15 mlx5h16
stage "$host" isolated
vm shell "$dpu" -- sudo systemctl restart openvswitch-switch.service
deadline=$((SECONDS+60))
until vm shell "$dpu" -- test -f /run/nico-local-mlx5/ready; do [[ $SECONDS -lt $deadline ]]; sleep 2; done
stage "$dpu" serve
stage "$host" traffic
stage "$host" denied
printf 'NICO_MLX5_DEVICE_FORWARDING_AND_RECOVERY_PASSED\n'
