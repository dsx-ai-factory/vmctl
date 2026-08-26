#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly REPOSITORY_DIR="$(cd -- "$SCRIPT_DIR/../../.." && pwd)"
readonly OUTPUT_DIR=${1:-"$REPOSITORY_DIR/build/linux-arm64"}

install -d -m 0755 "$OUTPUT_DIR"

CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build \
  -buildvcs=false -trimpath -ldflags='-s -w' \
  -o "$OUTPUT_DIR/nico-hardware-shim" \
  "$REPOSITORY_DIR/library/dpu/shims/nvue/cmd/nico-hardware-shim"
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build \
  -buildvcs=false -trimpath -ldflags='-s -w' \
  -o "$OUTPUT_DIR/nico-flint" \
  "$REPOSITORY_DIR/library/dpu/shims/flint/cmd/nico-flint"

printf 'Built ARM64 DPU shims in %s.\n' "$OUTPUT_DIR"
