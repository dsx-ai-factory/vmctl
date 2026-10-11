#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
dpf_example=$(cd -- "$test_dir/../.." && pwd)
grep -Fqx 'name: nico-local-dpf' "$dpf_example/vm.yaml"
if rg -n '\$repo_root/\.state|--state-dir[[:space:]]+.*\.state' "$dpf_example"; then
  echo "NICo example overrides the standard vm state directory: $dpf_example" >&2
  exit 1
fi
grep -Fq 'NICO_LOCAL_EXPECTED_MACHINE_PREFIX=nico-local-dpf \' \
  "$dpf_example/enroll.sh"

printf 'Canonical NICo DPF example preserves resource names and standard vm state.\n'
