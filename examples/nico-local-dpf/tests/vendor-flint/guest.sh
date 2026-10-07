#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run inside a DPU or its privileged NICo-agent container.
set -euo pipefail
[[ $(command -v flint) == /usr/bin/flint ]]
dpkg-query -S /usr/bin/flint
flint -v
report=$(flint -d /dev/mst/mt41692_pciconf0 q full)
printf '%s\n' "$report"
for field in 'FW Version' 'FW Release Date' 'Part Number' 'Description' 'Product Version' 'Base MAC'; do
  grep -Eq "^${field}:[[:space:]]+[^[:space:]]" <<<"$report"
done
grep -Eq '^PSID:[[:space:]]+VMCTL_SOFTWARE[[:space:]]*$' <<<"$report"

# NICo filters successful Flint queries by this product family.
grep -Eq '^Description:.*BlueField' <<<"$report"
