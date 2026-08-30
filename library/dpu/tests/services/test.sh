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

layer_output=$(vm image layers library/dpu)
mapfile -t layers <<<"$layer_output"
[[ ${#layers[@]} -eq 2 ]] || { printf 'DPU image has %s layers; expected 2.\n' "${#layers[@]}" >&2; exit 1; }
library_test_task 'wait for DPU SSH-over-vsock service' \
  wait_for_guest_service dpu sshd-vsock.socket
library_test_task 'wait for DPU Open vSwitch service' \
  wait_for_guest_service dpu openvswitch-switch
library_test_task 'validate DPU software and configuration' vm shell dpu -- sh -ceu '
  . /etc/os-release
  test "$VERSION_ID" = 26.04
  test "$(uname -m)" = aarch64
  command -v podman
  command -v ovs-vsctl
  command -v openssl
  command -v nico-hardware-shim
  command -v flint
  systemctl cat nico-hardware-shim.service >/dev/null
  systemctl cat vm-nico-dpu-agent.service >/dev/null
  systemctl cat vm-nico-dhcp-server.service >/dev/null
  test -d /var/lib/hbn/var/support/forge-dhcp
  test -e /usr/lib/aarch64-linux-gnu/libtss2-esys.so.0
  test -e /usr/lib/aarch64-linux-gnu/libtss2-tctildr.so.0
'
