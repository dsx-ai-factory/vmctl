#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$fixture/../.." && pwd)
stack=${MLX5_STACK:?Set MLX5_STACK to a disposable triple-attachment stack with an eight-CPU, 8 GiB DPU}
startup_timeout=$(python3 - "$example_dir/dpu/nico-local-hardware-init.service" <<'PY'
import configparser
import sys
unit = configparser.ConfigParser(interpolation=None)
with open(sys.argv[1]) as source:
    unit.read_file(source)
print(unit['Service']['TimeoutStartSec'])
PY
)
cleanup() {
    local status=$?
    trap - EXIT
    if ((status != 0)); then
        if ! vm logs mlx5-dpu >&2; then
            echo 'warning: could not collect DPU boot-pool diagnostics.' >&2
        fi
    fi
    if ! vm stack down --force -f "$stack"; then
        echo 'Native SF boot-pool stack cleanup failed.' >&2
        status=1
    fi
    exit "$status"
}
trap cleanup EXIT
vm stack up -f "$stack"
vm cp "$example_dir/dpu/native-sfs.py" mlx5-dpu:/tmp/nico-native-sfs.py
vm cp "$fixture/pool-guest.py" mlx5-dpu:/tmp/nico-native-pool-test.py
vm cp "$fixture/naming-guest.py" mlx5-dpu:/tmp/nico-native-naming-test.py
vm cp "$fixture/network-guest.py" mlx5-dpu:/tmp/nico-native-network-test.py
vm cp "$example_dir/dpu/00-nico-native-mlx5.network" mlx5-dpu:/tmp/00-nico-native-mlx5.network
vm shell mlx5-dpu -- sudo install -m 0644 /tmp/00-nico-native-mlx5.network \
    /etc/systemd/network/00-nico-native-mlx5.network
vm shell mlx5-dpu -- sudo networkctl reload
vm cp "$example_dir/dpu/10-nico-native-mlx5.link" mlx5-dpu:/tmp/10-nico-native-mlx5.link
vm shell mlx5-dpu -- sudo install -m 0644 /tmp/10-nico-native-mlx5.link \
    /etc/systemd/network/10-nico-native-mlx5.link
vm shell mlx5-dpu -- sudo udevadm control --reload
# systemd enforces the production boot deadline, including driver activation,
# bringing every endpoint/representor up, and checking restart reconciliation.
vm shell mlx5-dpu -- sudo systemd-run --quiet --wait --pipe --collect \
    --unit=nico-native-pool-test --property=Type=oneshot \
    "--property=TimeoutStartSec=$startup_timeout" \
    python3 /tmp/nico-native-pool-test.py
vm shell mlx5-dpu -- sudo python3 /tmp/nico-native-naming-test.py
vm shell mlx5-dpu -- sudo python3 /tmp/nico-native-network-test.py
vm shell mlx5-dpu -- sudo networkctl reload
vm shell mlx5-dpu -- sudo python3 /tmp/nico-native-network-test.py
