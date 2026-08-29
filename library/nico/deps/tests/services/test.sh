#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_LIBRARY_TEST_VM_BINARY:?VM_LIBRARY_TEST_VM_BINARY is required}"
: "${VM_LIBRARY_TEST_STATE_DIR:?VM_LIBRARY_TEST_STATE_DIR is required}"

vm() {
  "$VM_LIBRARY_TEST_VM_BINARY" --state-dir "$VM_LIBRARY_TEST_STATE_DIR" "$@"
}

layers=$(vm image layers library/nico-deps)
[[ $(wc -l <<<"$layers") -eq 2 ]] || {
  printf 'NICo dependency image does not have two layers\n' >&2
  exit 1
}

vm shell nico-deps -- sh -ceu '
  test -f /run/vm-nico-microk8s-ready
  /snap/bin/microk8s status --wait-ready >/dev/null
  curl --fail --silent http://localhost:32000/v2/ >/dev/null
  command -v docker
  command -v helmfile
  command -v kubectl
  command -v helm
'
