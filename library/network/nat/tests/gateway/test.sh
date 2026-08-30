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

layer_output=$(vm image layers library/nat)
mapfile -t layers <<<"$layer_output"
[[ ${#layers[@]} -eq 2 ]] || { printf 'NAT image has %s layers; expected 2.\n' "${#layers[@]}" >&2; exit 1; }
library_test_task 'wait for NAT nftables service' \
  wait_for_guest_service nat nftables
library_test_task 'wait for NAT resolver service' \
  wait_for_guest_service nat systemd-resolved
library_test_task 'validate NAT gateway configuration' vm shell nat -- sh -ceu '
  test "$(sysctl -n net.ipv4.ip_forward)" = 1
  ip -o -4 address show | grep -Fq "10.84.0.1/24"
  grep -Fq "DNSStubListenerExtra=10.84.0.1" /etc/systemd/resolved.conf.d/vm-internal.conf
  sudo nft list ruleset | grep -Fq masquerade
'
