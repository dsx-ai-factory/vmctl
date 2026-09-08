#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$(command -v vm || true)}
POWER_CONTROLLER_PORT=${NICO_REDFISH_POWER_VSOCK_PORT:-4051}

absolute_path() {
  path=$1
  directory=$(CDPATH= cd -- "$(dirname -- "$path")" && pwd)
  printf '%s/%s\n' "$directory" "$(basename -- "$path")"
}

VM_BIN=$(absolute_path "$VM_BIN")

[ -n "$VM_BIN" ] && [ -x "$VM_BIN" ] || { echo "installed vm is unavailable in PATH" >&2; exit 1; }

if ! systemctl --user is-active --quiet vm-daemon.service ||
  ! "$VM_BIN" ps -q >/dev/null 2>&1; then
  echo "vm-daemon.service is not ready for the selected vm executable" >&2
  echo "hint: start the matching user daemon before enrolling the lab" >&2
  exit 1
fi

echo "vm-daemon.service owns BMC power control on host vsock port $POWER_CONTROLLER_PORT"
