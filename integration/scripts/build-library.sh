#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

if [[ $# -lt 1 || $# -gt 2 ]]; then
  printf 'Usage: %s <catalog-image> [build|push|build-push]\n' "$0" >&2
  exit 2
fi
readonly TARGET=$1
readonly ACTION=${2:-build-push}
readonly CATALOG_TOOL="$REPOSITORY_DIR/build/bin/vm-library"

case "$ACTION" in
  build | push | build-push) ;;
  *)
    printf 'Unsupported reusable-library action: %s\n' "$ACTION" >&2
    exit 2
    ;;
esac

require_file "$CATALOG_TOOL"
"$CATALOG_TOOL" --repository-dir "$REPOSITORY_DIR" validate >/dev/null
readonly SOURCE_DIR="$("$CATALOG_TOOL" --repository-dir "$REPOSITORY_DIR" image "$TARGET" source)"
readonly TARGET_SLUG="$("$CATALOG_TOOL" --repository-dir "$REPOSITORY_DIR" image "$TARGET" slug)"
readonly PARENT="$("$CATALOG_TOOL" --repository-dir "$REPOSITORY_DIR" image "$TARGET" parent)"
readonly EXPECTED_LAYERS="$("$CATALOG_TOOL" --repository-dir "$REPOSITORY_DIR" image "$TARGET" layers)"
readonly BUILD_INPUTS_SCRIPT="$(dirname -- "$SOURCE_DIR")/build-inputs.sh"
readonly CLEANUP_BUILD_INPUTS_SCRIPT="$(dirname -- "$SOURCE_DIR")/cleanup-build-inputs.sh"

if [[ "${VM_INTEGRATION_CONTAINER:-}" != 1 ]]; then
  require_command docker
  run_in_launcher "$REPOSITORY_DIR/integration/scripts/build-library.sh" "$TARGET" "$ACTION"
fi

require_file "$REPOSITORY_DIR/build/bin/vm"
: "${NVCR_REPOSITORY:?NVCR_REPOSITORY must name the NVCR repository}"
: "${VM_INTEGRATION_LIBRARY_TAG:?VM_INTEGRATION_LIBRARY_TAG must name an immutable library image tag}"

readonly VM_BINARY="$REPOSITORY_DIR/build/bin/vm"
readonly STATE_DIR="$REPOSITORY_DIR/.state/integration-library-$TARGET_SLUG"
readonly LOCAL_TAG="library/$TARGET"
readonly MANIFEST_DIGEST_FILE="$STATE_DIR/$TARGET_SLUG.manifest-digest"
install -d -m 0700 "$STATE_DIR"
start_vm_daemon "$VM_BINARY" "$STATE_DIR/vm-daemon.log"
build_inputs_prepared=false

cleanup_build_inputs() {
  if [[ "$build_inputs_prepared" != true ]]; then
    return
  fi
  if [[ -f "$CLEANUP_BUILD_INPUTS_SCRIPT" ]]; then
    bash "$CLEANUP_BUILD_INPUTS_SCRIPT"
  fi
  build_inputs_prepared=false
}

prepare_build_inputs() {
  local dpu_fingerprint= dpu_reference= dpu_tag=
  if [[ ! -f "$BUILD_INPUTS_SCRIPT" ]]; then
    return
  fi
  if [[ "$TARGET" == nico-lab ]]; then
    dpu_fingerprint=$("$REPOSITORY_DIR/scripts/library-ci.sh" image-fingerprint dpu)
    dpu_tag=$("$REPOSITORY_DIR/scripts/library-ci.sh" artifact-tag "$dpu_fingerprint")
    dpu_reference=$(VM_INTEGRATION_LIBRARY_TAG="$dpu_tag" \
      remote_library_tag_reference library/dpu)
  fi
  build_inputs_prepared=true
  VM_LIBRARY_BUILD_VM_BINARY="$VM_BINARY" \
  VM_LIBRARY_BUILD_STATE_DIR="$STATE_DIR" \
  VM_LIBRARY_BUILD_DPU_REFERENCE="$dpu_reference" \
    bash "$BUILD_INPUTS_SCRIPT"
}

cleanup_library_build() {
  local command_result=$? cleanup_result=0
  trap - EXIT
  if ! cleanup_build_inputs; then
    cleanup_result=1
  fi
  if ! stop_vm_daemon; then
    cleanup_result=1
  fi
  if [[ "$command_result" == 0 && "$cleanup_result" != 0 ]]; then
    command_result=$cleanup_result
  fi
  exit "$command_result"
}
trap cleanup_library_build EXIT

if [[ "$ACTION" == build || "$ACTION" == build-push ]]; then
  if [[ -n "$PARENT" ]]; then
    parent_tag="library/$PARENT"
    "$VM_BINARY" --state-dir "$STATE_DIR" image pull \
      --tag "$parent_tag" "$(remote_library_reference "$parent_tag")"
  fi
  prepare_build_inputs
  "$VM_BINARY" --state-dir "$STATE_DIR" image build -t "$LOCAL_TAG" "$SOURCE_DIR"
  cleanup_build_inputs
fi

layer_output=$("$VM_BINARY" --state-dir "$STATE_DIR" image layers "$LOCAL_TAG")
mapfile -t layers <<<"$layer_output"
if [[ ${#layers[@]} -ne $EXPECTED_LAYERS ]]; then
  printf 'Reusable-library image %s has %s layers; expected %s.\n' \
    "$LOCAL_TAG" "${#layers[@]}" "$EXPECTED_LAYERS" >&2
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
