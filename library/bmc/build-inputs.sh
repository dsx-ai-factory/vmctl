#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -le 1 ]] || {
  printf 'Usage: %s [amd64|arm64]\n' "$0" >&2
  exit 2
}

readonly IMAGE_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly OUTPUT_DIR="$IMAGE_DIR/output/shims"
readonly ARCHITECTURE=${1:-amd64}

if ! command -v go >/dev/null 2>&1; then
  printf 'BMC library build requires Go on the host.\n' >&2
  printf '  hint: install the Go version declared in go.mod, then retry the build\n' >&2
  exit 1
fi

case "$ARCHITECTURE" in
  amd64) build_script="$IMAGE_DIR/shims/build-amd64.sh" ;;
  arm64) build_script="$IMAGE_DIR/shims/build-arm64.sh" ;;
  *)
    printf 'BMC library architecture must be amd64 or arm64: %s\n' "$ARCHITECTURE" >&2
    exit 2
    ;;
esac

"$build_script" "$OUTPUT_DIR"

if [[ ! -x "$OUTPUT_DIR/vm-bmc-virsh" ]]; then
  printf 'BMC library build input is missing.\n' >&2
  printf '  expected executable: %s\n' "$OUTPUT_DIR/vm-bmc-virsh" >&2
  exit 1
fi

# Build the pinned, patched application into a local archive; no registry push.
readonly CONTAINER_DIR="$IMAGE_DIR/output/container/$ARCHITECTURE"
mkdir -p "$CONTAINER_DIR"
image_reference=$("$IMAGE_DIR/bmc-mock/image-reference.sh" localhost/vm-library)
BMC_MOCK_PLATFORM="linux/$ARCHITECTURE" "$IMAGE_DIR/bmc-mock/build.sh" \
  "$image_reference" --archive "$CONTAINER_DIR/bmc-mock.tar"
printf "BMC_MOCK_IMAGE='%s'\n" "$image_reference" >"$CONTAINER_DIR/image.env"
(cd "$CONTAINER_DIR" && sha256sum bmc-mock.tar >bmc-mock.tar.sha256)
