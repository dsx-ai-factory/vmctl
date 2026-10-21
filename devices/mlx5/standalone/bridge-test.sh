#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Own a fresh native host/VF and DPU bridge fixture, including cleanup.
set -euo pipefail
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
artifacts=${1:?usage: bridge-test.sh artifacts-directory}
[[ $# == 1 ]] || { echo "Expected one artifacts directory." >&2; exit 2; }
umask 077
install -d -m 0700 "$artifacts"
cleanup() {
    status=$?
    trap - EXIT
    for machine in mlx5-bridge-host mlx5-bridge-dpu; do
        if ! vm logs "$machine" >"$artifacts/$machine.log" 2>&1; then
            echo "Could not collect diagnostics for $machine." >&2
            status=1
        fi
        if ! vm shell "$machine" -- sudo dmesg >"$artifacts/$machine-dmesg.log" 2>&1; then
            echo "Could not collect diagnostics for $machine." >&2
            status=1
        fi
    done
    vm stack down -f "$fixture/bridge.yaml" --force >"$artifacts/cleanup.log" 2>&1 || status=1
    exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
vm stack up -f "$fixture/bridge.yaml"
vm shell mlx5-bridge-host -- sudo bash -se <<'GUEST'
set -euo pipefail
modprobe mlx5_core
if [[ -d /sys/module/mlx5_ib ]]; then rmmod mlx5_ib; fi
printf '1\n' > /sys/bus/pci/devices/0000:08:00.0/sriov_numvfs
udevadm settle
vf=(/sys/bus/pci/devices/0000:08:00.0/virtfn0/net/*)
[[ ${#vf[@]} == 1 && -d ${vf[0]} ]]
ip link set "${vf[0]##*/}" up
ip address add 198.18.49.1/24 dev "${vf[0]##*/}"
ip -6 address add fd00:49::1/64 dev "${vf[0]##*/}" nodad
GUEST
vm shell mlx5-bridge-dpu -- sudo bash -se <<'GUEST'
set -euo pipefail
if [[ -d /sys/module/mlx5_ib ]]; then rmmod mlx5_ib; fi
# Both PFs must own live eswitches, as they do after DPUAgent provisioning.
# A second PF left in legacy mode cannot expose cross-PF bridge callbacks.
for pci in 0000:03:00.0 0000:03:00.1; do
    uplink=(/sys/bus/pci/devices/$pci/net/*)
    [[ ${#uplink[@]} == 1 ]]
    ip link set "${uplink[0]##*/}" up
    devlink dev param set pci/$pci name flow_steering_mode value dmfs cmode runtime
    devlink dev eswitch set pci/$pci mode switchdev
done
udevadm settle
rep=''
for path in /sys/bus/pci/devices/0000:03:00.0/net/*; do
    [[ -r $path/phys_port_name ]] || continue
    if ! port=$(cat "$path/phys_port_name"); then
        echo "Cannot read native port identity: $path" >&2
        exit 1
    fi
    if [[ $port == c1pf0vf0 ]]; then rep=${path##*/}; fi
done
[[ -n $rep ]]
ip link set "$rep" up
ip address add 198.18.49.2/24 dev "$rep"
ip -6 address add fd00:49::2/64 dev "$rep" nodad
ip -br address
ping -c 5 -W 2 198.18.49.1
ping -6 -c 5 -W 2 fd00:49::1
ip address del 198.18.49.2/24 dev "$rep"
ip -6 address del fd00:49::2/64 dev "$rep"
ip link add br-comm-ch type bridge
ip link set "$rep" master br-comm-ch
ip link set "$rep" up
ip link set br-comm-ch up
ip address add 198.18.49.2/24 dev br-comm-ch
ip -6 address add fd00:49::2/64 dev br-comm-ch nodad
ip -d link show "$rep"
ip -br address show br-comm-ch
ping -c 5 -W 2 -M "do" -s 1472 198.18.49.1
ping -6 -c 5 -W 2 -M "do" -s 1452 fd00:49::1
bridge -d fdb show br br-comm-ch
bridge -d fdb show br br-comm-ch | grep -E "extern_learn.*offload"
GUEST
vm shell mlx5-bridge-host -- ping -c 5 -W 2 -M "do" -s 1472 198.18.49.2
vm shell mlx5-bridge-host -- ping -6 -c 5 -W 2 -M "do" -s 1452 fd00:49::2
for machine in mlx5-bridge-host mlx5-bridge-dpu; do
    vm shell "$machine" -- sudo bash -se <<'GUEST'
set -euo pipefail
messages=$(dmesg)
if grep -F 'hw csum failure' <<<"$messages"; then
    echo 'Receive checksum metadata did not match the packet.' >&2
    exit 1
fi
GUEST
done
printf 'MLX5_KERNEL_BRIDGE_FORWARDING_PASSED\n'
