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

library_source_directory() {
  case "$TARGET" in
    ubuntu-26.04-amd64 | ubuntu-26.04-arm64)
      printf '%s/library/roots/%s\n' "$REPOSITORY_DIR" "$TARGET"
      ;;
    *)
      printf '%s/library/%s\n' "$REPOSITORY_DIR" "$TARGET"
      ;;
  esac
}

readonly SOURCE_DIR="$(library_source_directory)"

prepare_host_build_inputs() {
  local build_inputs_script="$SOURCE_DIR/build-inputs.sh"
  if [[ "$ACTION" != build && "$ACTION" != build-push ]]; then
    return
  fi
  if [[ ! -f "$build_inputs_script" ]]; then
    return
  fi
  "$build_inputs_script"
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
    ubuntu-26.04-amd64 | ubuntu-26.04-arm64) ;;
    dpu)
      parent=library/ubuntu-26.04-arm64
      "$VM_BINARY" --state-dir "$STATE_DIR" image pull \
        --tag "$parent" "$(remote_library_reference "$parent")"
      ;;
    bmc | dhcp | nat | nico | pxe)
      parent=library/ubuntu-26.04-amd64
      "$VM_BINARY" --state-dir "$STATE_DIR" image pull \
        --tag "$parent" "$(remote_library_reference "$parent")"
      ;;
  esac
  "$VM_BINARY" --state-dir "$STATE_DIR" image build -t "$LOCAL_TAG" "$SOURCE_DIR"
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
    "$LOCAL_TAG" "$(remote_library_tag_reference "$LOCAL_TAG")")
  if [[ ! "$manifest_digest" =~ ^sha256:[0-9a-f]{64}$ ]]; then
    printf 'Reusable-library publication returned an invalid manifest digest: %s\n' \
      "$manifest_digest" >&2
    exit 1
  fi
  printf '%s\n' "$manifest_digest"
  (umask 077 && printf '%s\n' "$manifest_digest" >"$MANIFEST_DIGEST_FILE")
fi
