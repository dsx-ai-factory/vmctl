#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
POWER_CONTROLLER_PORT=${NICO_REDFISH_POWER_VSOCK_PORT:-4051}
legacy_unit=nico-local-vm-power-controller.service

absolute_path() {
  path=$1
  directory=$(CDPATH= cd -- "$(dirname -- "$path")" && pwd)
  printf '%s/%s\n' "$directory" "$(basename -- "$path")"
}

VM_BIN=$(absolute_path "$VM_BIN")
STATE_DIR=$(absolute_path "$STATE_DIR")

[ -x "$VM_BIN" ] || { echo "repository-built vm binary is missing: $VM_BIN" >&2; exit 1; }

if systemctl --user is-active --quiet vm-daemon.service &&
  "$VM_BIN" --state-dir "$STATE_DIR" list -q >/dev/null 2>&1; then
  echo "vm-daemon.service owns BMC power control on host vsock port $POWER_CONTROLLER_PORT"
  exit 0
fi

# Free the compatibility port if an older checkout left the transient
# controller installed. vm-daemon.service owns this port from now on.
if [ "$(systemctl --user show "$legacy_unit" --property LoadState --value 2>/dev/null || true)" != not-found ]; then
  systemctl --user stop "$legacy_unit"
fi
systemctl --user reset-failed "$legacy_unit" >/dev/null 2>&1 || true

# Register this exact executable as the long-lived runtime owner. The harmless
# list also durably registers this state directory for BMC CID resolution.
"$VM_BIN" setup
for attempt in $(seq 1 30); do
  if systemctl --user is-active --quiet vm-daemon.service &&
    "$VM_BIN" --state-dir "$STATE_DIR" list -q >/dev/null 2>&1; then
    echo "vm-daemon.service owns BMC power control on host vsock port $POWER_CONTROLLER_PORT"
    exit 0
  fi
  sleep 1
done
if systemctl --user is-active --quiet vm-daemon.service; then
  echo "vm-daemon.service did not accept the state-directory registration:" >&2
  echo "  state directory: $STATE_DIR" >&2
  if ! "$VM_BIN" --state-dir "$STATE_DIR" list -q >/dev/null; then
    echo "hint: inspect vm-daemon.service logs for registration failures" >&2
  fi
elif ! systemctl --user status vm-daemon.service --no-pager >&2; then
  echo "vm-daemon.service is not active" >&2
fi
echo "timed out starting vm-daemon.service" >&2
exit 1
