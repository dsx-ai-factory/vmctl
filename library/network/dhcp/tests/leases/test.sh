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

layer_output=$(vm image layers library/dhcp)
mapfile -t layers <<<"$layer_output"
[[ ${#layers[@]} -eq 2 ]] || { printf 'DHCP image has %s layers; expected 2.\n' "${#layers[@]}" >&2; exit 1; }
library_test_task 'wait for DHCP service' wait_for_guest_service dhcp dnsmasq
library_test_task 'validate DHCP server configuration' vm shell dhcp -- sh -ceu '
  grep -Fq "dhcp-option=option:router,10.83.0.1" /etc/dnsmasq.d/vm.conf
  grep -Fq "server=10.83.0.1" /etc/dnsmasq.d/vm.conf
  grep -Fiq "02:00:00:83:00:10" /var/lib/misc/dnsmasq.leases
'
library_test_task 'validate DHCP client lease' vm shell client -- sh -ceu '
  ip -4 -o address show | grep -Eq "10\\.83\\.0\\.[0-9]+/24"
  ip route show default | grep -Fq "via 10.83.0.1"
'
