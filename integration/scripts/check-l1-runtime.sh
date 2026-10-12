#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
. "$SCRIPT_DIR/lib.sh"
work_root=$(mktemp -d)
trap 'rm -rf -- "$work_root"' EXIT
passt() { return 0; }
systemctl() { printf 'Unexpected service-manager access.\n' >&2; return 91; }
unset DBUS_SESSION_BUS_ADDRESS
export XDG_RUNTIME_DIR="$work_root/no-user-session"
prepare_l1_runtime "$work_root/config"
[[ "$XDG_RUNTIME_DIR" == "$L1_RUNTIME_DIR" && -d "$L1_RUNTIME_DIR" ]]
[[ "$XDG_CONFIG_HOME" == "$work_root/config" ]]
[[ ! -e "$L1_RUNTIME_DIR/systemd" ]]
[[ "$(stat -c '%a' "$L1_RUNTIME_DIR")" == 700 ]]
remove_vm_runtime_directory "$L1_RUNTIME_DIR"
[[ ! -e "$L1_RUNTIME_DIR" ]]
if rg -q 'run_in_launcher|build/bin/' "$SCRIPT_DIR/run-l1-compat.sh"; then
  printf 'L1 compatibility must use PATH commands on the prepared host.\n' >&2
  exit 1
fi
printf 'L1 runtime is isolated and requires no user service manager.\n'
