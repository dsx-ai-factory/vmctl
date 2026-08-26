#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_INTEGRATION_STATE_DIR:?VM_INTEGRATION_STATE_DIR is required}"
readonly TEST_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly VM_BINARY="${VM_INTEGRATION_VM_BINARY:-/usr/local/bin/vm}"
readonly DATA_MAC="02:00:00:90:00:02"

vm() {
  "$VM_BINARY" --state-dir "$VM_INTEGRATION_STATE_DIR" "$@"
}

guest_interface() {
  local machine=$1 mac=$2
  vm shell "$machine" -- sh -ceu '
    ip -o link show | awk -v mac="$1" \
      '\''tolower($0) ~ "link/ether " tolower(mac) {sub(/:$/, "", $2); print $2; exit}'\''
  ' vm-find-interface "$mac"
}

wait_for_interface() {
  local machine=$1 mac=$2 iface
  for _ in $(seq 1 60); do
    if iface=$(guest_interface "$machine" "$mac" 2>/dev/null) && [[ -n "$iface" ]]; then
      printf '%s\n' "$iface"
      return
    fi
    sleep 1
  done
  printf '%s did not discover NIC %s\n' "$machine" "$mac" >&2
  return 1
}

configure_interface() {
  local machine=$1 iface=$2 address=$3
  vm shell "$machine" -- sudo sh -ceu '
    ip link set dev "$1" up
    ip address replace "$2" dev "$1"
  ' vm-configure-interface "$iface" "$address"
}

wait_for_ping() {
  local machine=$1 target=$2
  for _ in $(seq 1 30); do
    if vm shell "$machine" -- ping -n -c 1 -W 1 "$target" >/dev/null 2>&1; then
      return
    fi
    sleep 1
  done
  printf '%s did not reach %s over the live-attached NIC\n' "$machine" "$target" >&2
  return 1
}

assert_reconciled() {
  local output
  local expected
  output=$(vm network reconcile --machine node)
  expected=$'node\tadmin\tattached\nnode\tdata\tattached'
  if [[ "$output" != "$expected" ]]; then
    printf 'unexpected network reconciliation output: %q\n' "$output" >&2
    return 1
  fi
}

attach_and_verify() {
  local peer_iface node_iface
  vm stack up --force -f "$TEST_DIR/attached.yaml" >/dev/null
  node_iface=$(wait_for_interface node "$DATA_MAC")
  peer_iface=$(wait_for_interface peer "02:00:00:90:00:03")
  configure_interface node "$node_iface" 10.90.0.2/24
  configure_interface peer "$peer_iface" 10.90.0.3/24
  wait_for_ping node 10.90.0.3
  wait_for_ping peer 10.90.0.2
  assert_reconciled
  assert_reconciled
}

vm stack ps -f "$TEST_DIR/vm.yaml"
attach_and_verify

read -r old_namespace old_tap < <(
  vm inspect node | python3 -c '
import json, sys
machine = json.load(sys.stdin)
nic = next(nic for nic in machine["runtime"]["nics"] if nic["network_id"] != machine["nics"][0]["network_id"])
print(nic["namespace_pid"], nic["tap"])
'
)

vm stack up --force -f "$TEST_DIR/vm.yaml" >/dev/null
if [[ -n "$(guest_interface node "$DATA_MAC")" ]]; then
  printf 'detached NIC %s remained visible in node\n' "$DATA_MAC" >&2
  exit 1
fi
if sudo -n nsenter --target "$old_namespace" --net -- \
    ip link show dev "$old_tap" >/dev/null 2>&1; then
  printf 'detached TAP %s remained in namespace %s\n' \
    "$old_tap" "$old_namespace" >&2
  exit 1
fi

attach_and_verify
vm stack up --force -f "$TEST_DIR/vm.yaml" >/dev/null

printf 'dynamic-network-attachments proved live discovery, traffic, reconciliation, detach cleanup, and retry.\n'
