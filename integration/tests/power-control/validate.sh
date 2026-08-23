#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_INTEGRATION_STATE_DIR:?VM_INTEGRATION_STATE_DIR is required}"
readonly TEST_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly VM_BINARY="${VM_INTEGRATION_VM_BINARY:-/usr/local/bin/vm}"

vm() {
  "$VM_BINARY" --state-dir "$VM_INTEGRATION_STATE_DIR" "$@"
}

power_request() {
  local machine=$1 payload=$2
  vm shell "$machine" -- sh -ceu \
    'printf "%s\n" "$1" | socat STDIO,ignoreeof VSOCK-CONNECT:2:4051' \
    vm-power-request "$payload"
}

expect_response() {
  local stage=$1 actual=$2 expected=$3
  if [[ "$actual" != "$expected" ]]; then
    printf '%s returned %q; expected %q\n' \
      "$stage" "$actual" "$expected" >&2
    return 1
  fi
  printf 'power-control: %s passed\n' "$stage"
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
  printf 'target did not return with a new boot ID\n' >&2
  return 1
}

vm stack ps -f "$TEST_DIR/vm.yaml"

state=$(power_request bmc '{"operation":"state"}')
expect_response 'authorized state query' "$state" '{"power_state":"on"}'

rejected=$(power_request intruder '{"operation":"state"}')
expect_response 'unauthorized state query' "$rejected" \
  '{"error":"BMC peer is not authorized to control a machine"}'

initial_boot=$(vm shell target -- cat /proc/sys/kernel/random/boot_id)
restarted=$(power_request bmc \
  '{"operation":"apply","action":"ForceRestart"}')
expect_response 'forced restart' "$restarted" '{"power_state":"on"}'
restart_boot=$(wait_for_new_boot "$initial_boot")
printf 'power-control: forced restart changed the guest boot ID\n'

powered_off=$(power_request bmc \
  '{"operation":"apply","action":"ForceOff"}')
expect_response 'forced power off' "$powered_off" '{"power_state":"off"}'
off_state=$(power_request bmc '{"operation":"state"}')
expect_response 'powered-off state query' "$off_state" '{"power_state":"off"}'
target_status=$(vm inspect target)
if ! grep -Fq '"state": "stopped"' <<<"$target_status"; then
  printf 'forced power off left an unexpected target record:\n%s\n' \
    "$target_status" >&2
  exit 1
fi

powered_on=$(power_request bmc '{"operation":"apply","action":"On"}')
expect_response 'power on' "$powered_on" '{"power_state":"on"}'
power_on_boot=$(wait_for_new_boot "$restart_boot")
printf 'power-control: power on returned with a new guest boot ID\n'
on_state=$(power_request bmc '{"operation":"state"}')
expect_response 'powered-on state query' "$on_state" '{"power_state":"on"}'

printf 'power-control authorized one BMC, rejected an intruder, and verified restart, off, and on.\n'
