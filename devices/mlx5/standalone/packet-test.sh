#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Run inside the existing standalone stack lifecycle; test.sh owns cleanup.
set -euo pipefail
readonly fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
for machine in mlx5-host mlx5-dpu; do
    vm cp "$fixture/network-guest.sh" "$machine:/tmp/mlx5-network"
    vm cp "$fixture/traffic.py" "$machine:/tmp/mlx5-traffic.py"
done
vm shell mlx5-dpu -- sudo bash /tmp/mlx5-network dpu
vm shell mlx5-host -- sudo bash /tmp/mlx5-network host
vm shell mlx5-host -- ping -c 4 -W 3 198.18.0.1
vm shell mlx5-dpu -- sudo ip netns exec mlx5-peer ping -c 4 -W 3 198.18.0.2
vm shell mlx5-dpu -- sudo systemd-run --unit mlx5-tcp-dpu --collect \
    ip netns exec mlx5-peer python3 /tmp/mlx5-traffic.py serve 198.18.0.1
vm shell mlx5-host -- python3 /tmp/mlx5-traffic.py test 198.18.0.1
vm shell mlx5-host -- sudo systemd-run --unit mlx5-tcp-host --collect \
    python3 /tmp/mlx5-traffic.py serve 198.18.0.2
vm shell mlx5-dpu -- sudo ip netns exec mlx5-peer python3 /tmp/mlx5-traffic.py test 198.18.0.2
vm shell mlx5-dpu -- sudo bash /tmp/mlx5-network counters
vm shell mlx5-dpu -- sudo /usr/local/libexec/mlx5-standalone native-link 0 nomaster
if vm shell mlx5-host -- ping -c 2 -W 2 198.18.0.1; then
    echo 'Traffic unexpectedly survived removal of DPU bridge forwarding.' >&2
    exit 1
fi
vm shell mlx5-dpu -- sudo /usr/local/libexec/mlx5-standalone native-link 0 master br-mlx5
vm shell mlx5-host -- ping -c 4 -W 3 198.18.0.1
# Exercise real inter-attachment fragmentation and the server packet BAR with
# frames exceeding the core peer transport's 4 KiB message limit.
vm shell mlx5-host -- sudo bash /tmp/mlx5-network host-mtu 9216
vm shell mlx5-dpu -- sudo bash /tmp/mlx5-network dpu-mtu 9216
vm shell mlx5-host -- ping -c 3 -W 3 -M do -s 9188 198.18.0.1
vm shell mlx5-dpu -- sudo ip netns exec mlx5-peer ping -c 3 -W 3 -M do -s 9188 198.18.0.2
vm shell mlx5-dpu -- sudo systemd-run --unit mlx5-jumbo-tcp-dpu --collect \
    ip netns exec mlx5-peer python3 /tmp/mlx5-traffic.py serve 198.18.0.1
vm shell mlx5-host -- python3 /tmp/mlx5-traffic.py test 198.18.0.1
vm shell mlx5-host -- sudo systemd-run --unit mlx5-jumbo-tcp-host --collect \
    python3 /tmp/mlx5-traffic.py serve 198.18.0.2
vm shell mlx5-dpu -- sudo ip netns exec mlx5-peer python3 /tmp/mlx5-traffic.py test 198.18.0.2
vm shell mlx5-host -- sudo bash /tmp/mlx5-network host-mtu 1500
vm shell mlx5-dpu -- sudo bash /tmp/mlx5-network dpu-mtu 1500
printf 'MLX5_PF_JUMBO_FORWARDING_PASSED\n'
printf 'MLX5_PF_DPU_FORWARDING_PASSED\n'
