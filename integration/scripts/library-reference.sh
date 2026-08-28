#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

remote_library_repository() {
  local image=$1 repository_name
  : "${NVCR_REPOSITORY:?NVCR_REPOSITORY must name the NVCR repository}"
  case "$image" in
    library/*) ;;
    *)
      printf 'Invalid reusable-library image tag: %s\n' "$image" >&2
      return 1
      ;;
  esac
  # The local slash is a catalog namespace. NVCR repositories must remain a
  # single path component beneath the configured organization or team.
  repository_name=${image#library/}
  repository_name=${repository_name//\//-}
  printf '%s/library-%s\n' "${NVCR_REPOSITORY%/}" "$repository_name"
}

remote_library_reference() {
  local image=$1 repository
  : "${VM_INTEGRATION_LIBRARY_TAG:?VM_INTEGRATION_LIBRARY_TAG must name an immutable library image tag}"
  repository=$(remote_library_repository "$image") || return
  printf '%s:%s\n' "$repository" "$VM_INTEGRATION_LIBRARY_TAG"
}
