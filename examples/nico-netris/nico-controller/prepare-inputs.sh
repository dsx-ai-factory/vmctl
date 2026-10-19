#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ $# == 1 ]] || { echo 'usage: prepare-inputs.sh OUTPUT_DIRECTORY' >&2; exit 2; }
directory=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
mkdir -p "$1"
output=$(realpath "$1")
# The image compiles its own Go helpers after cache lookup.
python3 "$directory/render-inputs.py" "$output"
(
  cd "$output"
  sha256sum topology.json native-doca-spec.json > SHA256SUMS
)
