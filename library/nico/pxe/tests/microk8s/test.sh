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

library_test_task 'validate NICo PXE image layers' \
  validate_library_image_layers library/nico-pxe-amd64:latest 4 'NICo PXE image'
library_test_task 'validate NICo PXE provisioning mode' vm shell nico-pxe -- sh -ceu '
  test "$(cat /usr/share/nico/provisioning-mode)" = pxe
  /snap/bin/microk8s status --wait-ready >/dev/null
  /snap/bin/microk8s kubectl rollout status \
    deployment/nico-api -n nico-system --timeout=30s >/dev/null
  /snap/bin/microk8s kubectl rollout status \
    deployment/nico-rest-api -n nico-rest --timeout=30s >/dev/null
'
