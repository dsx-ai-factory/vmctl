#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly REPOSITORY_DIR="${VM_LIBRARY_CI_REPOSITORY_DIR:-$(cd -- "$SCRIPT_DIR/.." && pwd)}"
readonly LIBRARY_DIR="$REPOSITORY_DIR/library"
readonly CATALOG_TOOL="${VM_LIBRARY_CATALOG_TOOL:-$REPOSITORY_DIR/build/bin/vm-library}"
# shellcheck source=../integration/scripts/library-reference.sh
. "$REPOSITORY_DIR/integration/scripts/library-reference.sh"

usage() {
  printf 'Usage: %s image-fingerprint <image>\n' "$0" >&2
  printf '       %s test-fingerprint <test>\n' "$0" >&2
  printf '       %s artifact-tag <fingerprint>\n' "$0" >&2
  printf '       %s registry-digest <image> <fingerprint>\n' "$0" >&2
}

validate_image() {
  [[ -x "$CATALOG_TOOL" ]] || {
    printf 'Reusable-library catalog tool is missing: %s\n' "$CATALOG_TOOL" >&2
    printf '  hint: run just build before calculating library fingerprints\n' >&2
    return 1
  }
  "$CATALOG_TOOL" --repository-dir "$REPOSITORY_DIR" image "$1" tag >/dev/null
}

validate_fingerprint() {
  if [[ "$1" =~ ^[0-9a-f]{64}$ ]]; then
    return
  fi
  printf 'Invalid reusable-library input fingerprint: %s\n' "$1" >&2
  return 2
}

image_source_directory() {
  local image=$1
  validate_image "$image" || return
  "$CATALOG_TOOL" --repository-dir "$REPOSITORY_DIR" image "$image" source
}

image_parent() {
  local image=$1
  validate_image "$image" || return
  "$CATALOG_TOOL" --repository-dir "$REPOSITORY_DIR" image "$image" parent
}

append_tree_files() {
  local -n destination=$1
  local directory=$2 file
  [[ -d "$directory" ]] || return
  while IFS= read -r -d '' file; do
    destination+=("$file")
  done < <(find "$directory" -type f -print0)
}

append_image_tree_files() {
  local -n destination=$1
  local directory=$2 file
  [[ -d "$directory" ]] || return
  while IFS= read -r -d '' file; do
    destination+=("$file")
  done < <(find "$directory" -type f \
    ! -path '*/tests/*' \
    ! -path '*/output/*' \
    ! -name 'packer-manifest.json' \
    -print0)
}

append_production_go_files() {
  local -n destination=$1
  local directory file
  for directory in "$REPOSITORY_DIR/cmd" "$REPOSITORY_DIR/internal"; do
    [[ -d "$directory" ]] || continue
    while IFS= read -r -d '' file; do
      destination+=("$file")
    done < <(find "$directory" \
      \( -type d -name testdata -o -type f -name '*_test.go' \) -prune \
      -o -type f -print0)
  done
}

append_required_file() {
  local -n destination=$1
  local file=$2
  if [[ ! -f "$file" ]]; then
    printf 'Reusable-library fingerprint input is missing: %s\n' "$file" >&2
    return 1
  fi
  destination+=("$file")
}

append_shared_image_files() {
  local destination_name=$1 relative
  local -n destination=$destination_name
  for relative in \
      scripts/library-ci.sh \
      integration/scripts/build-library.sh \
      integration/scripts/lib.sh \
      integration/scripts/library-reference.sh \
      integration/Dockerfile \
      integration/Justfile \
      .github/actions/prep-environment/action.yml \
      .github/workflows/library-acceptance.yml \
      .github/workflows/library-image.yml \
      Justfile \
      install_just.sh \
      go.mod \
      go.sum \
      tools/builder/go.mod \
      tools/builder/go.sum; do
    append_required_file "$destination_name" "$REPOSITORY_DIR/$relative" || return
  done
  append_tree_files "$destination_name" "$REPOSITORY_DIR/packaging"
  append_tree_files "$destination_name" "$REPOSITORY_DIR/tools/builder"
  append_production_go_files "$destination_name"
}

hash_files_and_values() {
  local domain=$1 files_name=$2 values_name=$3
  local -n input_files=$files_name
  local -n input_values=$values_name
  local file relative mode digest value
  local -a sorted_files=()

  mapfile -t sorted_files < <(printf '%s\n' "${input_files[@]}" | LC_ALL=C sort -u)
  {
    printf '%s\0' "$domain"
    for file in "${sorted_files[@]}"; do
      [[ -f "$file" ]] || {
        printf 'Reusable-library fingerprint input is missing: %s\n' "$file" >&2
        return 1
      }
      case "$file" in
        "$REPOSITORY_DIR"/*) relative=${file#"$REPOSITORY_DIR"/} ;;
        *)
          printf 'Reusable-library fingerprint input is outside the repository: %s\n' "$file" >&2
          return 1
          ;;
      esac
      mode=$(stat -c '%a' "$file") || return
      digest=$(sha256sum "$file") || return
      digest=${digest%% *}
      printf 'file\0%s\0%s\0%s\0' "$relative" "$mode" "$digest"
    done
    for value in "${input_values[@]}"; do
      printf 'value\0%s\0' "$value"
    done
  } | sha256sum | awk '{ print $1 }'
}

image_fingerprint() {
  local image=$1 source_directory parent parent_fingerprint value
  local -a files=() values=()
  validate_image "$image" || return
  source_directory=$(image_source_directory "$image") || return
  if [[ -n "$source_directory" ]]; then
    append_image_tree_files files "$(dirname -- "$source_directory")"
    case "$source_directory" in
      "$LIBRARY_DIR"/network/*/build) append_tree_files files "$LIBRARY_DIR/runtime" ;;
    esac
  fi
  if [[ "$image" == nico-lab ]]; then
    # library/nico-lab consumes these build inputs outside its declared qcow
    # parent. Keep this narrow bridge until the catalog can model generic
    # non-parent artifacts and their source inputs directly.
    append_image_tree_files files "$LIBRARY_DIR/bmc/bmc-mock"
    value=$(image_fingerprint dpu) || return
    values+=("artifact:library/dpu:$value")
  fi
  append_shared_image_files files || return
  while IFS= read -r value; do
    [[ -n "$value" ]] && values+=("$value")
  done < <("$CATALOG_TOOL" --repository-dir "$REPOSITORY_DIR" image "$image" fingerprint-values)
  parent=$(image_parent "$image") || return
  if [[ -n "$parent" ]]; then
    parent_fingerprint=$(image_fingerprint "$parent") || return
    values+=("parent:$parent:$parent_fingerprint")
  fi
  hash_files_and_values "vm-library-image-v1:$image" files values
}

test_directory() {
  "$CATALOG_TOOL" --repository-dir "$REPOSITORY_DIR" test "$1" source
}

test_fingerprint() {
  local test=$1 directory image target fingerprint definition test_images
  local -a files=() values=()
  directory=$(test_directory "$test") || return
  append_tree_files files "$directory"
  for file in \
      "$REPOSITORY_DIR/library/run-test.sh" \
      "$REPOSITORY_DIR/library/process-cleanup.sh" \
      "$REPOSITORY_DIR/library/.Just" \
      "$REPOSITORY_DIR/Justfile" \
      "$REPOSITORY_DIR/scripts/library-ci.sh" \
      "$REPOSITORY_DIR/.github/actions/prep-environment/action.yml" \
      "$REPOSITORY_DIR/.github/workflows/library-acceptance.yml" \
      "$REPOSITORY_DIR/.github/workflows/library-image.yml"; do
    append_required_file files "$file" || return
  done
  definition=$("$CATALOG_TOOL" --repository-dir "$REPOSITORY_DIR" \
    test "$test" fingerprint-value) || return
  values+=("$definition")
  test_images=$("$CATALOG_TOOL" --repository-dir "$REPOSITORY_DIR" \
    test "$test" images) || return
  while IFS= read -r image; do
    [[ -n "$image" ]] || continue
    case "$image" in
      library/*) target=${image#library/} ;;
      *)
        printf 'Invalid reusable-library test image: %s\n' "$image" >&2
        return 1
        ;;
    esac
    fingerprint=$(image_fingerprint "$target") || return
    values+=("image:$image:$fingerprint")
  done <<<"$test_images"
  hash_files_and_values "vm-library-test-v1:$test" files values
}

artifact_tag() {
  local fingerprint=$1
  validate_fingerprint "$fingerprint" || return
  printf 'inputs-%s\n' "$fingerprint"
}

registry_digest() {
  local image=$1 fingerprint=$2 tag reference output digest status=0
  validate_image "$image" || return
  validate_fingerprint "$fingerprint" || return
  command -v docker >/dev/null || {
    printf 'Docker is required to inspect reusable-library registry artifacts.\n' >&2
    return 1
  }
  tag=$(artifact_tag "$fingerprint") || return
  reference=$(VM_INTEGRATION_LIBRARY_TAG="$tag" \
    remote_library_tag_reference "library/$image") || return
  output=$(docker buildx imagetools inspect "$reference" 2>&1) || status=$?
  if (( status != 0 )); then
    if grep -Eqi 'manifest unknown|not found|does not exist|no such manifest' <<<"$output"; then
      return 3
    fi
    printf 'Reusable-library registry artifact could not be inspected\n' >&2
    printf '  image reference: %s\n' "$reference" >&2
    printf '  system error: %s\n' "$output" >&2
    return "$status"
  fi
  digest=$(awk '$1 == "Digest:" { print $2; exit }' <<<"$output")
  if [[ ! "$digest" =~ ^sha256:[0-9a-f]{64}$ ]]; then
    printf 'Reusable-library registry returned an invalid manifest digest\n' >&2
    printf '  image reference: %s\n' "$reference" >&2
    printf '  observed digest: %s\n' "${digest:-missing}" >&2
    return 1
  fi
  printf '%s\n' "$digest"
}

case "${1:-}" in
  image-fingerprint)
    [[ $# -eq 2 ]] || { usage; exit 2; }
    image_fingerprint "$2"
    ;;
  test-fingerprint)
    [[ $# -eq 2 ]] || { usage; exit 2; }
    test_fingerprint "$2"
    ;;
  artifact-tag)
    [[ $# -eq 2 ]] || { usage; exit 2; }
    artifact_tag "$2"
    ;;
  registry-digest)
    [[ $# -eq 3 ]] || { usage; exit 2; }
    registry_digest "$2" "$3"
    ;;
  *)
    usage
    exit 2
    ;;
esac
