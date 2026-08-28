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

for executable in nico-hardware-shim nico-flint; do
  if [[ -x "$OUTPUT_DIR/$executable" ]]; then
    continue
  fi
  printf 'DPU library build input is missing.\n' >&2
  printf '  expected executable: %s\n' "$OUTPUT_DIR/$executable" >&2
  exit 1
done
