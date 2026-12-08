#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT

set -euo pipefail

: "${GITHUB_REPOSITORY:?GITHUB_REPOSITORY must identify the release repository}"
: "${VM_RELEASE_TAG:?VM_RELEASE_TAG must be the checked release tag}"
: "${VM_RELEASE_REVISION:?VM_RELEASE_REVISION must be the validated release commit}"

tag_object=$(gh api --method POST "repos/$GITHUB_REPOSITORY/git/tags" \
  -f "tag=$VM_RELEASE_TAG" \
  -f "message=vmctl $VM_RELEASE_TAG" \
  -f "object=$VM_RELEASE_REVISION" \
  -f type=commit \
  --jq '.sha')

# Create the ref atomically so a concurrent run cannot replace an existing tag.
gh api --method POST "repos/$GITHUB_REPOSITORY/git/refs" \
  -f "ref=refs/tags/$VM_RELEASE_TAG" \
  -f "sha=$tag_object" \
  --silent
