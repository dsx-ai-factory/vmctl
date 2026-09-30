#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly IMAGE_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly OUTPUT_DIR="$IMAGE_DIR/output/shims"

if ! command -v go >/dev/null 2>&1; then
  printf 'DPU library build requires Go on the host.\n' >&2
  printf '  hint: install the Go version declared in go.mod, then retry the build\n' >&2
  exit 1
fi

"$IMAGE_DIR/shims/build-arm64.sh" "$OUTPUT_DIR"

backend_cc=${DPU_CC:-aarch64-linux-gnu-gcc}
if ! command -v "$backend_cc" >/dev/null 2>&1; then
  printf 'DPU backend build requires an ARM64 C compiler: %s\n' "$backend_cc" >&2
  exit 1
fi
CGO_ENABLED=1 CC="$backend_cc" GOOS=linux GOARCH=arm64 go -C "$IMAGE_DIR/../../devices/mlx5" build \
  -trimpath -o "$OUTPUT_DIR/mlx5-backend" ./cmd/mlx5-backend

for executable in nico-hardware-shim nico-flint mlx5-backend; do
  if [[ -x "$OUTPUT_DIR/$executable" ]]; then
    continue
  fi
  printf 'DPU library build input is missing.\n' >&2
  printf '  expected executable: %s\n' "$OUTPUT_DIR/$executable" >&2
  exit 1
done
