#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_LIBRARY_TEST_VM_BINARY:?VM_LIBRARY_TEST_VM_BINARY is required}"
: "${VM_LIBRARY_TEST_STATE_DIR:?VM_LIBRARY_TEST_STATE_DIR is required}"

vm() {
  "$VM_LIBRARY_TEST_VM_BINARY" --state-dir "$VM_LIBRARY_TEST_STATE_DIR" "$@"
}

layer_output=$(vm image layers library/ubuntu-26.04-arm64)
mapfile -t layers <<<"$layer_output"
[[ ${#layers[@]} -eq 1 ]] || { printf 'arm64 root has %s layers; expected 1.\n' "${#layers[@]}" >&2; exit 1; }
vm shell root -- sh -ceu '
  . /etc/os-release
  test "$VERSION_ID" = 26.04
  test "$(uname -m)" = aarch64
  systemctl is-active --quiet sshd-vsock.socket
'
