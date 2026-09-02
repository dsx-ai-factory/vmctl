#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

[ "$#" -le 1 ] || {
  echo "usage: $0 [NICO_VERSION]" >&2
  exit 2
}

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
VM_STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

for focused_test in "$example_dir"/tests/*/test.sh; do
  [ -f "$focused_test" ] || continue
  bash "$focused_test"
done

cleanup() {
  status=$?
  trap - EXIT INT TERM
  if [ "$status" -eq 0 ] && [ "${NICO_LOCAL_KEEP:-false}" != true ]; then
    VM_BIN="$VM_BIN" VM_STATE_DIR="$VM_STATE_DIR" "$example_dir/down.sh"
  elif [ "$status" -ne 0 ]; then
    echo "NICo-local lab retained for diagnosis; clean it with $example_dir/down.sh" >&2
  fi
  exit "$status"
}
trap cleanup EXIT INT TERM

VM_BIN="$VM_BIN" VM_STATE_DIR="$VM_STATE_DIR" "$example_dir/run.sh" "$@"
VM_BIN="$VM_BIN" VM_STATE_DIR="$VM_STATE_DIR" "$example_dir/verify-firmware.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$VM_STATE_DIR" "$example_dir/verify-agents.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$VM_STATE_DIR" "$example_dir/get-token.sh" |
  VM_BIN="$VM_BIN" VM_STATE_DIR="$VM_STATE_DIR" \
    "$example_dir/configure-vpc.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$VM_STATE_DIR" "$example_dir/verify-vpc.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$VM_STATE_DIR" "$example_dir/verify-power-control.sh" 1 dpu
VM_BIN="$VM_BIN" VM_STATE_DIR="$VM_STATE_DIR" "$example_dir/verify-vpc.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$VM_STATE_DIR" "$example_dir/verify-control-plane-restart.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$VM_STATE_DIR" "$example_dir/verify-agents.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$VM_STATE_DIR" "$example_dir/verify-vpc.sh"

echo "NICo firmware policy, VPC isolation, DPU Scout and agents, Redfish power, certificate portability, and restart recovery passed end to end."
