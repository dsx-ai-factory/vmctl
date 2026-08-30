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

layer_output=$(vm image layers library/pxe)
mapfile -t layers <<<"$layer_output"
[[ ${#layers[@]} -eq 2 ]] || { printf 'PXE image has %s layers; expected 2.\n' "${#layers[@]}" >&2; exit 1; }
library_test_task 'wait for PXE HTTP service' wait_for_guest_service pxe nginx
library_test_task 'wait for PXE TFTP service' wait_for_guest_service pxe tftpd-hpa
library_test_task 'validate PXE service content' vm shell pxe -- sh -ceu '
  grep -Fq "http://10.85.0.2/vmlinuz" /srv/tftp/boot.ipxe
  test -s /srv/http/ubuntu-26.04-live-server-amd64.iso
  test -s /srv/http/vmlinuz
  test -s /srv/http/initrd
  python3 -c '\''import urllib.request; urllib.request.urlopen("http://10.85.0.2/autoinstall/meta-data", timeout=10).read()'\''
'
