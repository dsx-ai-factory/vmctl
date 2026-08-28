#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

if [[ $# -lt 1 || $# -gt 2 ]]; then
  printf 'Usage: %s <ubuntu-26.04-amd64|ubuntu-26.04-arm64|bmc|dhcp|dpu|nat|nico|pxe> [build|push|build-push]\n' "$0" >&2
  exit 2
fi
readonly TARGET=$1
readonly ACTION=${2:-build-push}

case "$TARGET" in
  ubuntu-26.04-amd64 | ubuntu-26.04-arm64 | bmc | dhcp | dpu | nat | nico | pxe) ;;
  *)
    printf 'Unsupported reusable-library build target: %s\n' "$TARGET" >&2
    exit 2
    ;;
esac
case "$ACTION" in
  build | push | build-push) ;;
  *)
    printf 'Unsupported reusable-library action: %s\n' "$ACTION" >&2
    exit 2
    ;;
esac

prepare_host_build_inputs() {
  if [[ "$ACTION" != build && "$ACTION" != build-push ]]; then
    return
  fi

  case "$TARGET" in
    bmc)
      require_command go
      "$REPOSITORY_DIR/library/bmc/shims/build-amd64.sh" \
        "$REPOSITORY_DIR/library/bmc/output/shims"
      ;;
    dpu)
      require_command go
      "$REPOSITORY_DIR/library/dpu/shims/build-arm64.sh" \
        "$REPOSITORY_DIR/library/dpu/output/shims"
      ;;
  esac
}

if [[ "${VM_INTEGRATION_CONTAINER:-}" != 1 ]]; then
  require_command docker
  prepare_host_build_inputs
  run_in_launcher "$REPOSITORY_DIR/integration/scripts/build-library.sh" "$TARGET" "$ACTION"
fi

require_file "$REPOSITORY_DIR/build/bin/vm"
: "${NVCR_REPOSITORY:?NVCR_REPOSITORY must name the NVCR repository}"
: "${VM_INTEGRATION_LIBRARY_TAG:?VM_INTEGRATION_LIBRARY_TAG must name an immutable library image tag}"

readonly VM_BINARY="$REPOSITORY_DIR/build/bin/vm"
readonly STATE_DIR="$REPOSITORY_DIR/.state/integration-library-$TARGET"
readonly LOCAL_TAG="library/$TARGET"
readonly MANIFEST_DIGEST_FILE="$STATE_DIR/$TARGET.manifest-digest"
install -d -m 0700 "$STATE_DIR"
start_vm_daemon "$VM_BINARY" "$STATE_DIR/vm-daemon.log"
trap stop_vm_daemon EXIT

if [[ "$ACTION" == build || "$ACTION" == build-push ]]; then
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
    bmc | dhcp | nat | nico | pxe)
      source_dir="$REPOSITORY_DIR/library/$TARGET"
      parent=library/ubuntu-26.04-amd64
      "$VM_BINARY" --state-dir "$STATE_DIR" image pull \
        --tag "$parent" "$(remote_library_reference "$parent")"
      ;;
  esac
  case "$TARGET" in
    bmc)
      require_file "$source_dir/output/shims/vm-bmc-virsh"
      ;;
    dpu)
      require_file "$source_dir/output/shims/nico-hardware-shim"
      require_file "$source_dir/output/shims/nico-flint"
      ;;
  esac
  "$VM_BINARY" --state-dir "$STATE_DIR" image build -t "$LOCAL_TAG" "$source_dir"
fi

layer_output=$("$VM_BINARY" --state-dir "$STATE_DIR" image layers "$LOCAL_TAG")
mapfile -t layers <<<"$layer_output"
expected_layers=2
if [[ "$TARGET" == ubuntu-26.04-amd64 || "$TARGET" == ubuntu-26.04-arm64 ]]; then
  expected_layers=1
fi
if [[ ${#layers[@]} -ne $expected_layers ]]; then
  printf 'Reusable-library image %s has %s layers; expected %s.\n' \
    "$LOCAL_TAG" "${#layers[@]}" "$expected_layers" >&2
  exit 1
fi

if [[ "$ACTION" == push || "$ACTION" == build-push ]]; then
  manifest_digest=$("$VM_BINARY" --state-dir "$STATE_DIR" image push \
    "$LOCAL_TAG" "$(remote_library_reference "$LOCAL_TAG")")
  if [[ ! "$manifest_digest" =~ ^sha256:[0-9a-f]{64}$ ]]; then
    printf 'Reusable-library publication returned an invalid manifest digest: %s\n' \
      "$manifest_digest" >&2
    exit 1
  fi
  printf '%s\n' "$manifest_digest"
  (umask 077 && printf '%s\n' "$manifest_digest" >"$MANIFEST_DIGEST_FILE")
fi
