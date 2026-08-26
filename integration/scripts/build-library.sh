#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

if [[ $# -ne 1 ]]; then
  printf 'Usage: %s <ubuntu-26.04-amd64|ubuntu-26.04-arm64|dhcp|dpu|nat|pxe>\n' "$0" >&2
  exit 2
fi
readonly TARGET=$1

case "$TARGET" in
  ubuntu-26.04-amd64 | ubuntu-26.04-arm64 | dhcp | dpu | nat | pxe) ;;
  *)
    printf 'Unsupported reusable-library build target: %s\n' "$TARGET" >&2
    exit 2
    ;;
esac

if [[ "${VM_INTEGRATION_CONTAINER:-}" != 1 ]]; then
  require_command docker
  run_in_launcher "$REPOSITORY_DIR/integration/scripts/build-library.sh" "$TARGET"
fi

require_file "$REPOSITORY_DIR/build/bin/vm"
: "${NVCR_REPOSITORY:?NVCR_REPOSITORY must name the NVCR repository}"
: "${VM_INTEGRATION_LIBRARY_TAG:?VM_INTEGRATION_LIBRARY_TAG must name an immutable library image tag}"

readonly VM_BINARY="$REPOSITORY_DIR/build/bin/vm"
readonly STATE_DIR="$REPOSITORY_DIR/.state/integration-library-$TARGET"
readonly LOCAL_TAG="library/$TARGET"
install -d -m 0700 "$STATE_DIR"
start_vm_daemon "$VM_BINARY" "$STATE_DIR/vm-daemon.log"
trap stop_vm_daemon EXIT

case "$TARGET" in
  ubuntu-26.04-amd64 | ubuntu-26.04-arm64)
    source_dir="$REPOSITORY_DIR/library/roots/$TARGET"
    ;;
  dpu)
    source_dir="$REPOSITORY_DIR/library/$TARGET"
    parent=library/ubuntu-26.04-arm64
    "$VM_BINARY" --state-dir "$STATE_DIR" image pull \
      --tag "$parent" "$(remote_library_reference "$parent")"
    ;;
  dhcp | nat | pxe)
    source_dir="$REPOSITORY_DIR/library/$TARGET"
    parent=library/ubuntu-26.04-amd64
    "$VM_BINARY" --state-dir "$STATE_DIR" image pull \
      --tag "$parent" "$(remote_library_reference "$parent")"
    ;;
esac

"$VM_BINARY" --state-dir "$STATE_DIR" image build -t "$LOCAL_TAG" "$source_dir"
"$VM_BINARY" --state-dir "$STATE_DIR" image push \
  "$LOCAL_TAG" "$(remote_library_reference "$LOCAL_TAG")"
