#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
stratum_source=$repo_root/../sim-pods/sources/stratum

for source in \
  "$stratum_source/Cargo.toml" \
  "$stratum_source/Cargo.lock" \
  "$stratum_source/rust-toolchain.toml" \
  "$stratum_source/.lab-source-revision"; do
  [ -f "$source" ] || {
    echo "required pinned Stratum source input is missing: $source" >&2
    echo "run $example_dir/prepare-sources.sh after authorizing its Git operations" >&2
    exit 1
  }
done

if ! systemctl --user is-active --quiet vm-daemon.service &&
  ! pgrep -f '[v]m daemon' >/dev/null 2>&1; then
  "$VM_BIN" --state-dir "$STATE_DIR" setup
fi
if [[ ${RMS_LOCAL_BUILD_IMAGE:-0} == 1 ]]; then
  "$VM_BIN" --state-dir "$STATE_DIR" stack build -f "$example_dir/vm.yaml"
fi
"$VM_BIN" --state-dir "$STATE_DIR" stack up -f "$example_dir/vm.yaml"
VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" "$example_dir/export-networks.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" "$example_dir/verify-vms.sh"
