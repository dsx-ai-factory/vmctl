#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

"$example_dir/stop-power-controller.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" "$example_dir/detach-nico.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" "$example_dir/unexport-networks.sh"
"$VM_BIN" --state-dir "$STATE_DIR" stack down --force --remove-orphans -f "$example_dir/vm.yaml"
