#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Own a fresh triple-attachment stack, including cleanup after failed acceptance.
set -euo pipefail
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
stack=${MLX5_STACK:-"$fixture/vm.yaml"}
cleanup() {
    local status=$?
    trap - EXIT
    if ! vm stack down --force -f "$stack"; then
        echo 'Native SF stack cleanup failed.' >&2
        status=1
    fi
    exit "$status"
}
trap cleanup EXIT
vm stack up -f "$stack"
vm cp "$fixture/sf-guest.py" mlx5-dpu:/tmp/mlx5-sf.py
vm cp "$fixture/traffic.py" mlx5-dpu:/tmp/mlx5-traffic.py
if [[ -n ${MLX5_OVS_DEB_DIR:-} ]]; then
    packages=("$MLX5_OVS_DEB_DIR"/*.deb)
    [[ -f ${packages[0]} ]]
    vm shell mlx5-dpu -- sudo install -d -m 1777 /tmp/mlx5-ovs-debs
    for package in "${packages[@]}"; do
        vm cp "$package" "mlx5-dpu:/tmp/mlx5-ovs-debs/${package##*/}"
    done
    vm shell mlx5-dpu -- sudo bash -c \
        'set -e; install -m 0644 /tmp/mlx5-ovs-debs/*.deb /var/cache/apt/archives/; DEBIAN_FRONTEND=noninteractive apt-get -o DPkg::Lock::Timeout=120 --no-download install -y openvswitch-switch'
else
    vm shell mlx5-dpu -- sudo apt-get -o DPkg::Lock::Timeout=120 update
    vm shell mlx5-dpu -- sudo env DEBIAN_FRONTEND=noninteractive apt-get -o DPkg::Lock::Timeout=120 install -y openvswitch-switch
fi
vm shell mlx5-dpu -- sudo systemctl start openvswitch-switch
vm shell mlx5-dpu -- sudo python3 /tmp/mlx5-sf.py
