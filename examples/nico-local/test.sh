#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

[ "$#" -eq 0 ] || {
  echo "usage: $0" >&2
  exit 2
}

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
VM_STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
. "$example_dir/select-instances.sh"
nico_local_select_instances
export NICO_LOCAL_DPU_NUMBERS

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

VM_BIN="$VM_BIN" VM_STATE_DIR="$VM_STATE_DIR" "$example_dir/run.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$VM_STATE_DIR" "$example_dir/verify-agents.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$VM_STATE_DIR" "$example_dir/verify-power-control.sh" \
  "$NICO_LOCAL_FIRST_DPU_NUMBER" dpu
VM_BIN="$VM_BIN" VM_STATE_DIR="$VM_STATE_DIR" "$example_dir/verify-control-plane-restart.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$VM_STATE_DIR" "$example_dir/verify-agents.sh"

echo "NICo, DPU Scout and agents, Redfish power, certificate portability, and restart recovery passed end to end."
