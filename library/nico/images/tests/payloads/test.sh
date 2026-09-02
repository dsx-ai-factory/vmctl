#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_LIBRARY_TEST_VM_BINARY:?VM_LIBRARY_TEST_VM_BINARY is required}"
: "${VM_LIBRARY_TEST_STATE_DIR:?VM_LIBRARY_TEST_STATE_DIR is required}"
: "${VM_LIBRARY_TEST_HELPERS:?VM_LIBRARY_TEST_HELPERS is required}"

# shellcheck source=/dev/null
. "$VM_LIBRARY_TEST_HELPERS"

vm() {
  "$VM_LIBRARY_TEST_VM_BINARY" --state-dir "$VM_LIBRARY_TEST_STATE_DIR" "$@"
}

library_test_task 'validate NICo payload image layers' \
  validate_library_image_layers library/nico-images:latest 3 'NICo payload image'
library_test_task 'validate embedded NICo payloads' vm shell nico-images -- sh -ceu '
  test -s /usr/share/nico/source-revision
  test -s /usr/share/nico/image-tag
  test -s /usr/share/nico/forge-scout
  test -x /usr/share/nico/forge-scout
  for artifact in ipxe.efi scout.efi scout.squashfs; do
    test -s "/usr/share/nico/boot-artifacts/x86_64/$artifact"
  done
  microk8s status --wait-ready >/dev/null
  curl --fail --silent http://localhost:32000/v2/ >/dev/null
'
