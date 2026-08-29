#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly REPOSITORY_DIR="$(cd -- "$SCRIPT_DIR/.." && pwd)"
readonly BUILDER="$REPOSITORY_DIR/build/bin/library-builder"
readonly CATALOG="$REPOSITORY_DIR/build/bin/vm-library"
readonly LIBRARY_DIR="$REPOSITORY_DIR/library"

for tool in "$BUILDER" "$CATALOG"; do
  if [[ -x "$tool" ]]; then
    continue
  fi
  printf 'Library planning tool is missing\n' >&2
  printf '  expected executable: %s\n' "$tool" >&2
  printf '  hint: run just build before validating the library plan\n' >&2
  exit 1
done

mapfile -t planned_images < <("$BUILDER" --library-dir "$LIBRARY_DIR" images)
mapfile -t catalog_images < <("$CATALOG" --repository-dir "$REPOSITORY_DIR" images)

planned_names=$(printf '%s\n' "${planned_images[@]#library/}" | LC_ALL=C sort)
catalog_names=$(printf '%s\n' "${catalog_images[@]}" | LC_ALL=C sort)
if [[ "$planned_names" != "$catalog_names" ]]; then
  printf 'Library build plan and acceptance catalog name different images\n' >&2
  printf '  planned images:\n%s\n' "$planned_names" >&2
  printf '  catalog images:\n%s\n' "$catalog_names" >&2
  printf '  hint: add or remove the matching acceptance metadata with the build recipe\n' >&2
  exit 1
fi

for full_name in "${planned_images[@]}"; do
  image=${full_name#library/}
  planned_source=$("$BUILDER" --library-dir "$LIBRARY_DIR" node "$full_name" build-directory)
  catalog_source=$("$CATALOG" --repository-dir "$REPOSITORY_DIR" image "$image" source)
  catalog_source=${catalog_source#"$LIBRARY_DIR"/}
  if [[ "$planned_source" != "$catalog_source" ]]; then
    printf 'Library image build directory disagrees with its acceptance metadata\n' >&2
    printf '  image: %s\n' "$full_name" >&2
    printf '  planned directory: %s\n' "$planned_source" >&2
    printf '  catalog directory: %s\n' "$catalog_source" >&2
    printf '  hint: make catalog source mirror the discovered build directory\n' >&2
    exit 1
  fi

  planned_parent=$("$BUILDER" --library-dir "$LIBRARY_DIR" node "$full_name" parent)
  catalog_parent=$("$CATALOG" --repository-dir "$REPOSITORY_DIR" image "$image" parent)
  if [[ -n "$catalog_parent" ]]; then
    catalog_parent="library/$catalog_parent"
  fi
  if [[ "$planned_parent" != "$catalog_parent" ]]; then
    printf 'Library image parent disagrees with its acceptance metadata\n' >&2
    printf '  image: %s\n' "$full_name" >&2
    printf '  planned parent: %s\n' "${planned_parent:-none}" >&2
    printf '  catalog parent: %s\n' "${catalog_parent:-none}" >&2
    printf '  hint: make catalog parent mirror local.vm_from in the Packer recipe\n' >&2
    exit 1
  fi
done

printf 'Library build plan and acceptance metadata agree.\n'
