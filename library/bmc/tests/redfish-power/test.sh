#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_LIBRARY_TEST_VM_BINARY:?VM_LIBRARY_TEST_VM_BINARY is required}"
: "${VM_LIBRARY_TEST_STATE_DIR:?VM_LIBRARY_TEST_STATE_DIR is required}"
: "${VM_LIBRARY_TEST_STACK:?VM_LIBRARY_TEST_STACK is required}"
readonly SYSTEM_URL='https://127.0.0.1/redfish/v1/Systems/1'
readonly RESET_URL="$SYSTEM_URL/Actions/ComputerSystem.Reset"

vm() {
  "$VM_LIBRARY_TEST_VM_BINARY" --state-dir "$VM_LIBRARY_TEST_STATE_DIR" "$@"
}

wait_for_new_boot() {
  local previous=$1 current
  for _ in $(seq 1 120); do
    if current=$(vm shell target -- cat /proc/sys/kernel/random/boot_id 2>/dev/null) \
        && [[ -n "$current" && "$current" != "$previous" ]]; then
      printf '%s\n' "$current"
      return
    fi
    sleep 1
  done
  printf 'target did not obtain a new boot ID after the Redfish ForceRestart\n' >&2
  return 1
}

layer_output=$(vm image layers library/bmc)
mapfile -t layers <<<"$layer_output"
if [[ ${#layers[@]} -ne 2 ]]; then
  printf 'BMC image has %s layers; expected 2.\n' "${#layers[@]}" >&2
  exit 1
fi

vm stack ps -f "$VM_LIBRARY_TEST_STACK"
vm shell bmc -- systemctl is-active --quiet vm-bmc-mock.service

system=$(vm shell bmc -- curl --fail --silent --show-error --insecure \
  --user root:redfish "$SYSTEM_URL")
if [[ "$system" != *'"PowerState":"On"'* ]]; then
  printf 'Redfish reported an unexpected target state: %s\n' "$system" >&2
  exit 1
fi

initial_boot=$(vm shell target -- cat /proc/sys/kernel/random/boot_id)
status=$(vm shell bmc -- curl --silent --show-error --insecure \
  --output /dev/null --write-out '%{http_code}' \
  --user root:redfish \
  --header 'Content-Type: application/json' \
  --request POST \
  --data '{"ResetType":"ForceRestart"}' \
  "$RESET_URL")
if [[ "$status" != 204 ]]; then
  printf 'Redfish ForceRestart returned HTTP %s; expected 204\n' "$status" >&2
  exit 1
fi

wait_for_new_boot "$initial_boot" >/dev/null
printf 'bmc-redfish-power: authenticated Redfish ForceRestart rebooted the paired target VM.\n'
