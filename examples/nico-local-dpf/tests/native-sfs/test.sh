#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
PYTHONDONTWRITEBYTECODE=1 python3 "$(dirname -- "$0")/test.py"
PYTHONDONTWRITEBYTECODE=1 python3 "$(dirname -- "$0")/budget_test.py"
bash "$(dirname -- "$0")/capacity.sh"
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
for configured in 33 63 97; do
  ready=$(jq -cn --arg configured "$configured" '{items:[range(2) | {status:{capacity:{"nvidia.com/bf_sf":$configured},allocatable:{"nvidia.com/bf_sf":$configured}}}]}')
  jq -e --argjson count 2 --argjson configured "$configured" -f "$example_dir/dpu/native-sf-resources.jq" <<<"$ready" >/dev/null
  for field in capacity allocatable; do
    if jq --arg field "$field" --arg value "$((configured - 1))" '.items[0].status[$field]["nvidia.com/bf_sf"]=$value' <<<"$ready" |
      jq -e --argjson count 2 --argjson configured "$configured" -f "$example_dir/dpu/native-sf-resources.jq" >/dev/null; then
      echo 'Insufficient or unhealthy native SF capacity passed acceptance' >&2; exit 1
    fi
  done
done
