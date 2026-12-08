#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT

set -euo pipefail

readonly release_tag="${VM_RELEASE_TAG:-${GITHUB_REF_NAME:?a release tag is required}}"
: "${VM_RELEASE_VERSION:?VM_RELEASE_VERSION must be the release version without a leading v}"
readonly OUTPUT_DIR="${OUTPUT_DIR:-dist}"

if [[ ! "$VM_RELEASE_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+([+-][0-9A-Za-z.-]+)?$ ]]; then
  printf 'Release version is not supported: %s\n' "$VM_RELEASE_VERSION" >&2
  exit 2
fi
if [[ "$release_tag" != "v$VM_RELEASE_VERSION" ]]; then
  printf 'Release tag %s does not match version %s.\n' "$release_tag" "$VM_RELEASE_VERSION" >&2
  exit 2
fi

assets=(
  "$OUTPUT_DIR/SHA256SUMS"
  "$OUTPUT_DIR/vm-${VM_RELEASE_VERSION}-linux-amd64.tar.gz"
  "$OUTPUT_DIR/vm-${VM_RELEASE_VERSION}-linux-arm64.tar.gz"
)
for asset in "${assets[@]}"; do
  if [[ ! -f "$asset" ]]; then
    printf 'Release asset is missing: %s\n' "$asset" >&2
    exit 1
  fi
done

changelog_url="${GITHUB_SERVER_URL:-https://github.com}/${GITHUB_REPOSITORY:-dsx-ai-factory/vmctl}/blob/$release_tag/CHANGELOG.md"
arguments=(
  release create "$release_tag"
  "${assets[@]}"
  --verify-tag
  --title "vm $VM_RELEASE_VERSION"
  --notes "See the [changelog for vm ${VM_RELEASE_VERSION}](${changelog_url})."
)
if [[ "$VM_RELEASE_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+- ]]; then
  arguments+=(--prerelease --latest=false)
fi

gh "${arguments[@]}"
