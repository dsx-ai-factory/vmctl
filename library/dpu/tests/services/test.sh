#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_LIBRARY_TEST_VM_BINARY:?VM_LIBRARY_TEST_VM_BINARY is required}"
: "${VM_LIBRARY_TEST_STATE_DIR:?VM_LIBRARY_TEST_STATE_DIR is required}"

vm() {
  "$VM_LIBRARY_TEST_VM_BINARY" --state-dir "$VM_LIBRARY_TEST_STATE_DIR" "$@"
}

layer_output=$(vm image layers library/dpu)
mapfile -t layers <<<"$layer_output"
[[ ${#layers[@]} -eq 2 ]] || { printf 'DPU image has %s layers; expected 2.\n' "${#layers[@]}" >&2; exit 1; }
vm shell dpu -- sh -ceu '
  . /etc/os-release
  test "$VERSION_ID" = 26.04
  test "$(uname -m)" = aarch64
  systemctl is-active --quiet sshd-vsock.socket
  systemctl is-active --quiet openvswitch-switch
  command -v podman
  command -v ovs-vsctl
  command -v openssl
  command -v nico-hardware-shim
  command -v flint
  podman --version >/dev/null
  ovs-vsctl --version >/dev/null
  openssl version >/dev/null
  test -e /dev/mst/mt41692_pciconf0
  DPU_FACTORY_MAC=02:00:00:01:00:02 \
    flint -d /dev/mst/mt41692_pciconf0 q full | \
    grep -F "Description: BlueField-3 DPU" >/dev/null
  systemctl cat nico-hardware-shim.service >/dev/null
  systemctl cat vm-nico-container-storage-reset.service | \
    grep -F "ExecStart=/usr/bin/podman system reset --force" >/dev/null
  systemctl cat vm-nico-dpu-agent.service >/dev/null
  systemctl cat vm-nico-dhcp-server.service | \
    grep -F "Requires=nico-hardware-shim.service vm-nico-container-storage-reset.service" >/dev/null
  test -d /var/lib/hbn/var/support/forge-dhcp
  test -e /usr/lib/aarch64-linux-gnu/libtss2-esys.so.0
  test -e /usr/lib/aarch64-linux-gnu/libtss2-tctildr.so.0
'
