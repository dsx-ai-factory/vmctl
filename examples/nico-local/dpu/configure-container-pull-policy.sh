#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

[ "$#" -eq 2 ] || {
  echo "usage: $0 AGENT_UNIT DHCP_UNIT" >&2
  exit 2
}

for unit in "$@"; do
  [ -f "$unit" ] || {
    echo "NICo DPU service unit is missing: $unit" >&2
    exit 1
  }
  sed -i 's/--pull=always/--pull=never/g' "$unit"
done

if grep -Fq -- '--pull=always' "$@"; then
  echo "NICo DPU services still pull images during startup" >&2
  exit 1
fi
pull_count=$(grep -F -- '--pull=never' "$@" | wc -l | tr -d ' ')
[ "$pull_count" -eq 3 ] || {
  echo "NICo DPU services contain $pull_count no-pull directives, expected 3" >&2
  exit 1
}
