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

layer_output=$(vm image layers library/ubuntu-26.04-amd64)
mapfile -t layers <<<"$layer_output"
[[ ${#layers[@]} -eq 1 ]] || { printf 'amd64 root has %s layers; expected 1.\n' "${#layers[@]}" >&2; exit 1; }
library_test_task 'wait for amd64 SSH-over-vsock service' \
  wait_for_guest_service root sshd-vsock.socket
library_test_task 'validate amd64 root image' vm shell root -- sh -ceu '
  . /etc/os-release
  test "$VERSION_ID" = 26.04
  test "$(uname -m)" = x86_64
'
