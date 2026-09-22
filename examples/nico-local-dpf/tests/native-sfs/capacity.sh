#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
cat >"$fixture/devlink" <<'DEVLINK'
#!/bin/sh
set -eu
case "$*" in
  '-j dev show')
    printf '%s\n' '{"dev":{"auxiliary/mlx5_core.eth.0":{},"auxiliary/mlx5_core.sf.0":{},"pci/0000:03:00.0":{}}}' ;;
  '-j resource show pci/0000:03:00.0')
    printf '%s\n' '{"resources":{"pci/0000:03:00.0":[{"name":"max_local_SFs","size":97},{"name":"max_external_SFs","size":0}]}}' ;;
  *) echo 'Devlink identification ("bus_name/dev_name") expected' >&2; exit 1 ;;
esac
DEVLINK
chmod +x "$fixture/devlink"
capacity=$(PATH="$fixture:$PATH" sh "$example_dir/dpu/native-sf-capacity.sh")
[[ $capacity == 97 ]]
echo 'Native SF capacity uses the discovered PCI parent with stock devlink'
