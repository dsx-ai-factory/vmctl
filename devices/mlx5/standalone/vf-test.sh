#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# test.sh owns the stack. packet-test.sh has already proved the PF path.
set -euo pipefail
readonly fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
for machine in mlx5-host mlx5-dpu; do
    vm cp "$fixture/vf-guest.sh" "$machine:/tmp/mlx5-vf"
done

traffic() {
    local index=$1 iteration=$2
    vm shell mlx5-host -- sudo ip netns exec "mlx5-vf$index" ping -c 4 -W 3 198.18.0.1
    vm shell mlx5-dpu -- sudo ip netns exec "mlx5-peer$index" ping -c 4 -W 3 198.18.0.2
    vm shell mlx5-dpu -- sudo systemd-run --unit "mlx5-vf$index-tcp-dpu-$iteration" --collect \
        ip netns exec "mlx5-peer$index" python3 /tmp/mlx5-traffic.py serve 198.18.0.1
    vm shell mlx5-host -- sudo ip netns exec "mlx5-vf$index" python3 /tmp/mlx5-traffic.py test 198.18.0.1
    vm shell mlx5-host -- sudo systemd-run --unit "mlx5-vf$index-tcp-host-$iteration" --collect \
        ip netns exec "mlx5-vf$index" python3 /tmp/mlx5-traffic.py serve 198.18.0.2
    vm shell mlx5-dpu -- sudo ip netns exec "mlx5-peer$index" python3 /tmp/mlx5-traffic.py test 198.18.0.2
}

for iteration in initial recreated; do
    vm shell mlx5-host -- sudo bash /tmp/mlx5-vf enable
    vm shell mlx5-host -- sudo bash /tmp/mlx5-vf host
    vm shell mlx5-dpu -- sudo bash /tmp/mlx5-vf dpu
    traffic 1 "$iteration"
    traffic 2 "$iteration"
    vm shell mlx5-host -- ping -c 3 -W 3 198.18.0.1
    if [[ $iteration == initial ]]; then
        # All three isolated paths deliberately reuse the same IP addresses.
        # Removing only VF1's DPU bridge must affect neither PF nor VF2.
        vm shell mlx5-dpu -- sudo /usr/local/libexec/mlx5-standalone native-link 1 nomaster
        if vm shell mlx5-host -- sudo ip netns exec mlx5-vf1 ping -c 2 -W 2 198.18.0.1; then
            echo 'VF1 traffic escaped its DPU forwarding path.' >&2
            exit 1
        fi
        vm shell mlx5-host -- ping -c 3 -W 3 198.18.0.1
        vm shell mlx5-host -- sudo ip netns exec mlx5-vf2 ping -c 3 -W 3 198.18.0.1
        vm shell mlx5-dpu -- sudo /usr/local/libexec/mlx5-standalone native-link 1 master br-mlx5-1
        vm shell mlx5-host -- sudo ip netns exec mlx5-vf1 ping -c 3 -W 3 198.18.0.1
    fi
    vm shell mlx5-host -- sudo bash /tmp/mlx5-vf disable
    vm shell mlx5-host -- ping -c 3 -W 3 198.18.0.1
done
vm shell mlx5-dpu -- sudo bash /tmp/mlx5-vf counters
vm shell mlx5-host -- sudo bash /tmp/mlx5-vf health
printf 'MLX5_VF_DPU_FORWARDING_PASSED\n'
