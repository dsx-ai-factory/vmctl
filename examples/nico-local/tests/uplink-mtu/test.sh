#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
if rg -q 'bash.*configure-hbn-uplink-mtu\.sh' "$example_dir/provision-dpf.sh"; then
  echo 'Provisioning must use modeled CNI headroom, not override NICo service-chain MTUs' >&2
  exit 1
fi
test ! -e "$example_dir/configure-hbn-uplink-mtu.sh"
test ! -e "$example_dir/dpu/native-uplink-mtu.jq"
echo 'Provisioning leaves native service-chain MTUs untouched; the retired override is absent'
