#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly IMAGE_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly REPOSITORY_DIR="$(cd -- "$IMAGE_DIR/../../.." && pwd)"
readonly OUTPUT_DIR="$IMAGE_DIR/output"
readonly OUTPUT_BINARY="$OUTPUT_DIR/vm"

if ! command -v go >/dev/null 2>&1; then
  printf 'vmctl development image build requires Go on the host.\n' >&2
  printf '  hint: install the Go version declared in go.mod, then retry the build\n' >&2
  exit 1
fi

install -d -m 0755 "$OUTPUT_DIR"
(
  cd -- "$REPOSITORY_DIR"
  CGO_ENABLED=0 go build -buildvcs=false -trimpath \
    -o "$OUTPUT_BINARY" ./cmd/vm
)
