#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ $# == 1 ]] || { echo "usage: $0 NICO_VERSION" >&2; exit 2; }
version=$1
[[ $version =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$ && $version != *..* && $version != *.lock && $version != *. ]] || {
  echo 'NICo version must be a tag name or full lowercase commit SHA' >&2; exit 2;
}
if [[ $version =~ ^[0-9a-f]{40}$ ]]; then
  printf '%s\n' "$version"
else
  curl --fail --silent --show-error --location --connect-timeout 10 --max-time 60 \
    --header 'Accept: application/vnd.github+json' \
    --header 'X-GitHub-Api-Version: 2022-11-28' \
    "https://api.github.com/repos/NVIDIA/infra-controller/commits/$version" |
    jq -er '.sha | select(type == "string" and test("^[0-9a-f]{40}$"))'
fi
