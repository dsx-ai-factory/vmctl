#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# The owning standalone workflow installs the server reader and cleans up VMs.
set -euo pipefail
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
snapshot=$(vm shell mlx5-dpu -- sudo bash -c \
    'source /etc/mlx5-backend/nic.conf; exec mlx5-backend query --bar "$MLX5_SERVER_BAR"')
serial=$(python3 -c 'import json,sys; print(json.loads(sys.argv[1])["serial"])' "$snapshot")
if [[ -n ${1:-} && $serial != "$1" ]]; then
    echo 'The logical device serial changed across restart.' >&2
    exit 1
fi
for machine in mlx5-host mlx5-dpu; do
    vm cp "$fixture/identity-guest.py" "$machine:/var/tmp/mlx5-identity.py" >&2
    vm shell "$machine" -- sudo python3 /var/tmp/mlx5-identity.py "$serial" >&2
done
printf '%s\n' "$serial"
