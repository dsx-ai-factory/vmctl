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

prepare_host_build_inputs() {
  local build_inputs_script
  build_inputs_script="$(dirname -- "$SOURCE_DIR")/build-inputs.sh"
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
readonly STATE_DIR="$REPOSITORY_DIR/.state/integration-library-$TARGET_SLUG"
readonly LOCAL_TAG="library/$TARGET"
install -d -m 0700 "$STATE_DIR"
start_vm_daemon "$VM_BINARY" "$STATE_DIR/vm-daemon.log"
cleanup_library_build() {
  local command_result=$? cleanup_result=0
  trap - EXIT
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
  if [[ "$TARGET" == nico ]]; then
    "$VM_BINARY" --state-dir "$STATE_DIR" image build \
      -t library/nico-deps "$REPOSITORY_DIR/library/nico/deps/build"
    "$VM_BINARY" --state-dir "$STATE_DIR" image build \
      -t library/nico-images "$REPOSITORY_DIR/library/nico/images/build"
  fi
  "$VM_BINARY" --state-dir "$STATE_DIR" image build -t "$LOCAL_TAG" "$SOURCE_DIR"
fi

local_tags=("$LOCAL_TAG")
if [[ "$TARGET" == nico ]]; then
  local_tags=(library/nico-deps library/nico-images library/nico)
fi

expected_layer_count() {
  case "$1" in
    library/ubuntu-26.04-amd64 | library/ubuntu-26.04-arm64) printf '1\n' ;;
    library/nico-deps) printf '2\n' ;;
    library/nico-images) printf '3\n' ;;
    library/nico) printf '4\n' ;;
    *) printf '2\n' ;;
  esac
}

for local_tag in "${local_tags[@]}"; do
  layer_output=$("$VM_BINARY" --state-dir "$STATE_DIR" image layers "$local_tag")
  mapfile -t layers <<<"$layer_output"
  expected_layers=$(expected_layer_count "$local_tag")
  if [[ ${#layers[@]} -ne $expected_layers ]]; then
    printf 'Reusable-library image %s has %s layers; expected %s.\n' \
      "$local_tag" "${#layers[@]}" "$expected_layers" >&2
    exit 1
  fi
done

if [[ "$ACTION" == push || "$ACTION" == build-push ]]; then
  for local_tag in "${local_tags[@]}"; do
    manifest_digest=$("$VM_BINARY" --state-dir "$STATE_DIR" image push \
      "$local_tag" "$(remote_library_tag_reference "$local_tag")")
    if [[ ! "$manifest_digest" =~ ^sha256:[0-9a-f]{64}$ ]]; then
      printf 'Reusable-library publication for %s returned an invalid manifest digest: %s\n' \
        "$local_tag" "$manifest_digest" >&2
      exit 1
    fi
    if [[ ${#local_tags[@]} -eq 1 ]]; then
      printf '%s\n' "$manifest_digest"
    else
      printf '%s %s\n' "$local_tag" "$manifest_digest"
    fi
    digest_slug=${local_tag#library/}
    digest_slug=${digest_slug//\//--}
    digest_file="$STATE_DIR/$digest_slug.manifest-digest"
    (umask 077 && printf '%s\n' "$manifest_digest" >"$digest_file")
  done
fi
