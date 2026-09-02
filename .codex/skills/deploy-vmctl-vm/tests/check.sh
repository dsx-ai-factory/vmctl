#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly TEST_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly DEPLOY="$TEST_DIR/../scripts/deploy.sh"

help_output=$($DEPLOY --help)
grep -Fq -- 'usage: deploy.sh <up|down>' <<<"$help_output"
grep -Fq -- 'at least 200 GiB of root space' <<<"$help_output"
grep -Fq -- "DEFAULT_IMAGE_TAG='library/vmctl-dev:latest'" "$DEPLOY"
grep -Fq -- 'required image is unavailable:' "$DEPLOY"
if grep -Fq -- 'image build' "$DEPLOY"; then
  printf '%s\n' 'deploy.sh builds a repository image on the development host' >&2
  exit 1
fi

if "$DEPLOY" up >/dev/null 2>&1; then
  printf '%s\n' 'deploy.sh accepted an incomplete up request' >&2
  exit 1
fi
