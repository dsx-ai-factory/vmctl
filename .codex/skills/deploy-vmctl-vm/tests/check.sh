#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly TEST_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly DEPLOY="$TEST_DIR/../scripts/deploy.sh"
readonly RECIPE="$TEST_DIR/../assets/Image.pkr.hcl"

help_output=$($DEPLOY --help)
grep -Fq -- 'usage: deploy.sh <up|down>' <<<"$help_output"
grep -Fq -- 'at least 200 GiB of root space' <<<"$help_output"
grep -Fq -- 'vm_from = "library/ubuntu-26.04-amd64:latest"' "$RECIPE"
grep -Fq -- 'disk_size            = "220G"' "$RECIPE"

if "$DEPLOY" up >/dev/null 2>&1; then
  printf '%s\n' 'deploy.sh accepted an incomplete up request' >&2
  exit 1
fi
