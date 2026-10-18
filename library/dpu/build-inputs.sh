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

# Materialize all generated/shared payloads before vm hashes the recipe.
install -d -m 0755 "$IMAGE_DIR/build/inputs/dma-driver"
for executable in nico-hardware-shim nico-flint mlx5-backend; do
  install -m 0755 "$OUTPUT_DIR/$executable" "$IMAGE_DIR/build/inputs/$executable"
done
for source in mlx5_packet_dma.c Makefile dkms.conf; do
  install -m 0644 "$IMAGE_DIR/../../devices/mlx5/guest/dma-driver/$source" \
    "$IMAGE_DIR/build/inputs/dma-driver/$source"
done

for command in hardware-init firmware-media firmware-installer; do
  input_name=nico_local_${command//-/_}_binary
  CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -buildvcs=false -trimpath \
    -o "$IMAGE_DIR/build/inputs/$input_name" "$IMAGE_DIR/build/cmd/$command"
done

# Keep Scout and the controller on the same resolved upstream revision.
source "$IMAGE_DIR/../nico/source.env"
"$IMAGE_DIR/../nico/build-scout.sh" "${NICO_VERSION:-$NICO_UPSTREAM_COMMIT}" \
  "$IMAGE_DIR/build/inputs/nico_scout_binary" "$IMAGE_DIR/build/inputs/nico-revision"
