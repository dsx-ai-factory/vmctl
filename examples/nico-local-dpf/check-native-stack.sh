#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
VM_BIN=${VM_BIN:-vm}
allow_empty=${1:-false}
case $allow_empty in true|false) ;; *) echo 'expected true or false for allow-empty' >&2; exit 2;; esac
machines=$("$VM_BIN" ps --format json)
if ! jq -e --argjson allow_empty "$allow_empty" -f "$example_dir/dpu/native-stack.jq" \
    <<< "$machines" >/dev/null; then
  echo 'Native HBN requires a fresh stack with three separate DPU-to-ToR uplinks.' >&2
  echo '  expected topology: examples/nico-local-dpf/vm.yaml' >&2
  echo '  hint: Coordinate teardown of the old lab, then rebuild and run the complete owner journey; do not redirect a running shim-based deployment.' >&2
  exit 1
fi
