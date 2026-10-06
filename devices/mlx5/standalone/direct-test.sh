#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Run with the checkout's vm in PATH inside the disposable nested-KVM test VM.
set -euo pipefail
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
control=$(realpath -- "${1:?expected amd64 mlx5-control binary}")
[[ $# == 1 ]] || { echo "Expected one amd64 mlx5-control binary; this workflow uses direct.yaml." >&2; exit 2; }
stack=$fixture/direct.yaml
cleanup() {
    local result=$?
    trap - EXIT
    if ! vm stack down -f "$stack"; then
        echo 'Direct mlx5 stack cleanup failed.' >&2
        result=1
    fi
    exit "$result"
}
trap cleanup EXIT
vm stack up -f "$stack"
for machine in mlx5-direct-host mlx5-direct-dpu; do
    vm cp "$control" "$machine:/tmp/mlx5-control"
    vm cp "$fixture/guest.sh" "$machine:/tmp/mlx5-standalone"
    # The client-only installer checks the native PF and absence of a server.
    vm shell "$machine" -- sudo bash /tmp/mlx5-standalone install host
    vm shell "$machine" -- sudo /usr/local/libexec/mlx5-standalone client query
done
vm cp "$fixture/ovs-guest.sh" mlx5-direct-dpu:/tmp/ovs-install.sh
vm shell mlx5-direct-dpu -- sudo bash /tmp/ovs-install.sh
vm shell mlx5-direct-dpu -- sudo bash -se <<'GUEST'
set -euo pipefail
printf 'blacklist mlx5_ib\n' > /etc/modprobe.d/mlx5-ethernet-only.conf
if [[ -d /sys/module/mlx5_ib ]]; then rmmod mlx5_ib; fi
pf=$(/usr/local/libexec/mlx5-standalone find-client)
devlink dev eswitch set "pci/${pf##*/}" mode switchdev
representor=$(/usr/local/libexec/mlx5-standalone native-port 0)
uplink=''
for path in /sys/class/net/*; do
    if [[ -r $path/phys_port_name ]] && [[ $(cat "$path/phys_port_name" 2>/dev/null) == p0 ]]; then
        [[ -z $uplink ]]
        uplink=${path##*/}
    fi
done
[[ -n $uplink && ! -e /sys/class/net/mlx5d0 ]]
ovs-vsctl --timeout=5 add-br direct-br
for interface in "$uplink" "$representor"; do
    ovs-vsctl --timeout=5 add-port direct-br "$interface"
    ip link set "$interface" mtu 9216 up
done
ip link set direct-br mtu 9216 up
GUEST
vm shell mlx5-direct-host -- sudo bash -se <<'GUEST'
set -euo pipefail
pf=$(/usr/local/libexec/mlx5-standalone find-client)
interfaces=("$pf"/net/*)
[[ ${#interfaces[@]} == 1 ]]
interface=${interfaces[0]##*/}
ip link set "$interface" mtu 9216 up
ip address add 198.18.44.2/24 dev "$interface"
GUEST
vm shell mlx5-direct-peer -- sudo bash -se <<'GUEST'
set -euo pipefail
interface=''
for path in /sys/class/net/*; do
    if [[ $(cat "$path/address") == 02:00:00:44:00:01 ]]; then interface=${path##*/}; fi
done
[[ -n $interface ]]
ip link set "$interface" mtu 9216 up
ip address add 198.18.44.1/24 dev "$interface"
GUEST
for size in 56 1472 9188; do
    vm shell mlx5-direct-host -- ping -c 10 -W 2 -M do -s "$size" 198.18.44.1
    vm shell mlx5-direct-peer -- ping -c 10 -W 2 -M do -s "$size" 198.18.44.2
done
printf 'MLX5_DIRECT_UPLINK_FORWARDING_PASSED\n'
