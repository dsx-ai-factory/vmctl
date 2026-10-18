#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
cleanup_script=$test_dir/../../build/cleanup-x86-pxe.sh
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT

source_dir=$fixture/source
output_dir=$fixture/published
cache_dir=$fixture/cache
static_dir=$source_dir/pxe/static/blobs/internal/x86_64
mkdir -p "$static_dir" "$output_dir" \
  "$source_dir/pxe/.mkosi-package-cache" "$source_dir/pxe/mkosi.profiles" \
  "$cache_dir/cargo" "$cache_dir/sccache"
for artifact in ipxe.efi scout.efi scout.squashfs; do
  printf 'boot payload: %s\n' "$artifact" >"$static_dir/$artifact"
  cp "$static_dir/$artifact" "$output_dir/$artifact"
done
printf 'package cache\n' >"$source_dir/pxe/.mkosi-package-cache/package.deb"
printf 'cargo cache\n' >"$cache_dir/cargo/download"
printf 'compiler cache\n' >"$cache_dir/sccache/object"
printf 'source profile\n' >"$source_dir/pxe/mkosi.profiles/profile"
printf 'caller data\n' >"$cache_dir/keep"

assert_build_files_remain() {
  test -s "$static_dir/scout.squashfs"
  test -s "$source_dir/pxe/.mkosi-package-cache/package.deb"
  test -s "$cache_dir/cargo/download"
  test -s "$cache_dir/sccache/object"
}

# A partially published bundle must not lose the inputs needed to retry.
rm "$output_dir/scout.squashfs"
if bash "$cleanup_script" "$source_dir" "$output_dir" "$cache_dir" \
    >"$fixture/actual" 2>&1; then
  echo 'PXE cleanup accepted an incomplete published bundle' >&2
  exit 1
fi
printf 'published NICo x86 PXE artifact is missing or empty\n  expected path: %s\n' \
  "$output_dir/scout.squashfs" >"$fixture/expected"
cmp "$fixture/expected" "$fixture/actual"
assert_build_files_remain

# An older nonempty payload is not proof that this build was published.
printf 'old boot payload\n' >"$output_dir/scout.squashfs"
if bash "$cleanup_script" "$source_dir" "$output_dir" "$cache_dir" \
    >"$fixture/actual" 2>&1; then
  echo 'PXE cleanup accepted a different published bundle' >&2
  exit 1
fi
printf 'published NICo x86 PXE artifact could not be verified\n  build artifact: %s\n  published artifact: %s\n  hint: publish an identical copy before cleaning the build files\n' \
  "$static_dir/scout.squashfs" "$output_dir/scout.squashfs" >"$fixture/expected"
cmp "$fixture/expected" "$fixture/actual"
assert_build_files_remain

cp "$static_dir/scout.squashfs" "$output_dir/scout.squashfs"
sha256sum "$output_dir/"* >"$fixture/payloads.sha256"
bash "$cleanup_script" "$source_dir" "$output_dir" "$cache_dir"
test ! -e "$static_dir"
test ! -e "$source_dir/pxe/.mkosi-package-cache"
test ! -e "$cache_dir/cargo"
test ! -e "$cache_dir/sccache"
sha256sum --check --strict "$fixture/payloads.sha256"
test "$(cat "$source_dir/pxe/mkosi.profiles/profile")" = 'source profile'
test "$(cat "$cache_dir/keep")" = 'caller data'

printf 'NICo x86 PXE cleanup preserves published payloads and source inputs.\n'
