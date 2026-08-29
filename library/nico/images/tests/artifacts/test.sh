#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_LIBRARY_TEST_VM_BINARY:?VM_LIBRARY_TEST_VM_BINARY is required}"
: "${VM_LIBRARY_TEST_STATE_DIR:?VM_LIBRARY_TEST_STATE_DIR is required}"

vm() {
  "$VM_LIBRARY_TEST_VM_BINARY" --state-dir "$VM_LIBRARY_TEST_STATE_DIR" "$@"
}

layers=$(vm image layers library/nico-images)
[[ $(wc -l <<<"$layers") -eq 3 ]] || {
  printf 'NICo retained-images image does not have three layers\n' >&2
  exit 1
}

vm shell nico-images -- sh -ceu '
  test -s /usr/share/nico/forge-scout
  test -s /usr/share/nico/source-revision
  test -s /usr/share/nico/image-tag
  curl --fail --silent http://localhost:32000/v2/ >/dev/null
'
