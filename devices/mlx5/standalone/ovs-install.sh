#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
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
