#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
check() { awk -f "$example_dir/dpu/build/external-fmds.awk"; }
metric=carbide_dpu_agent_fmds_external_connected
printf '# TYPE %s gauge\n%s 1\n' "$metric" "$metric" | check
for invalid in "$metric 0" '' "$metric 2" "$metric unknown" \
  'carbide_dpu_agent_report_total{report_loop="fmds_push"} 1'; do
  if printf '%s\n' "$invalid" | check; then
    echo 'Accepted missing or inactive external FMDS' >&2
    exit 1
  fi
done
if printf '%s 1\n%s 0\n' "$metric" "$metric" | check; then
  echo 'Accepted ambiguous external FMDS state' >&2
  exit 1
fi
echo 'External FMDS verification rejects embedded fallback and missing state'
