#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly fixture
# vf-test.sh leaves both VFs disabled after proving their removal.
vm shell mlx5-host -- sudo bash /tmp/mlx5-vf enable
vm shell mlx5-host -- sudo bash /tmp/mlx5-vf host
vm cp "$fixture/ovs-guest.sh" mlx5-dpu:/tmp/mlx5-ovs.sh
if [[ -n ${MLX5_OVS_DEB_DIR:-} ]]; then
    packages=("$MLX5_OVS_DEB_DIR"/*.deb)
    [[ -f ${packages[0]} ]]
    vm shell mlx5-dpu -- sudo install -d -m 1777 /tmp/mlx5-ovs-debs
    for package in "${packages[@]}"; do
        vm cp "$package" "mlx5-dpu:/tmp/mlx5-ovs-debs/${package##*/}"
    done
    vm shell mlx5-dpu -- sudo bash /tmp/mlx5-ovs.sh /tmp/mlx5-ovs-debs
else
    vm shell mlx5-dpu -- sudo bash /tmp/mlx5-ovs.sh
fi
check_paths() {
    vm shell mlx5-host -- ping -c 4 -W 3 198.18.0.1
    vm shell mlx5-dpu -- sudo ip netns exec mlx5-peer ping -c 4 -W 3 198.18.0.2
    for index in 1 2; do
        vm shell mlx5-host -- sudo ip netns exec "mlx5-vf$index" ping -c 4 -W 3 198.18.0.1
        vm shell mlx5-dpu -- sudo ip netns exec "mlx5-peer$index" ping -c 4 -W 3 198.18.0.2
    done
}
check_paths
vm shell mlx5-dpu -- sudo systemd-run --unit mlx5-ovs-tcp-dpu --collect \
    ip netns exec mlx5-peer python3 /tmp/mlx5-traffic.py serve 198.18.0.1
vm shell mlx5-host -- python3 /tmp/mlx5-traffic.py test 198.18.0.1
vm shell mlx5-host -- sudo systemd-run --unit mlx5-ovs-tcp-host --collect \
    python3 /tmp/mlx5-traffic.py serve 198.18.0.2
vm shell mlx5-dpu -- sudo ip netns exec mlx5-peer python3 /tmp/mlx5-traffic.py test 198.18.0.2
vm shell mlx5-dpu -- sudo systemctl restart mlx5-backend@nic.service
check_paths
printf 'MLX5_OVS_RECONCILE_FORWARDING_PASSED\n'
