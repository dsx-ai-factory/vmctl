#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
# Run inside a DPU after installing packet.py beside this script.
script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
python3 "$script_dir/packet.py"
for port in p0virt p1virt; do
    ethtool -K "$port" gro on
done
systemctl restart mlx5-backend.service
for port in p0virt p1virt; do
    ethtool -k "$port" | awk '
        $1 == "generic-receive-offload:" { found = 1; disabled = ($2 == "off") }
        END { exit !(found && disabled) }
    '
done
python3 "$script_dir/packet.py"
systemctl is-active --quiet mlx5-backend.service mlx5-ovs.service mlx5-ovsdb.service
