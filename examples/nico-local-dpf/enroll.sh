#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -eq 0 ]] || {
  echo "usage: $0" >&2
  exit 2
}

example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
control_plane=nico-local-dpf-nico

[[ -x "$VM_BIN" ]] || {
  echo "repository-built vm is missing: $VM_BIN" >&2
  exit 1
}

VM_BIN="$VM_BIN" "$example_dir/get-token.sh" |
  NICO_REST_TOKEN_FILE=- \
  NICO_REST_URL=http://127.0.0.1:18388/v2/org/ncx/nico \
  NICO_LOCAL_EXPECTED_MACHINE_DPF=true \
  NICO_LOCAL_EXPECTED_MACHINE_PREFIX=nico-local-dpf \
    "$repo_root/library/nico/lab/configure-example.sh"

VM_BIN="$VM_BIN" "$example_dir/start-power-controller.sh"
dpf_pid=
cleanup_dpf() {
  status=$?
  trap - EXIT HUP INT TERM
  if [[ -n "$dpf_pid" ]] && kill -0 "$dpf_pid" 2>/dev/null; then
    if ! kill "$dpf_pid" 2>/dev/null; then
      echo "warning: failed to stop the DPF provisioning watcher" >&2
    fi
    if wait "$dpf_pid" 2>/dev/null; then
      :
    else
      watcher_status=$?
      case "$watcher_status" in
        143) ;;
        *) echo "warning: DPF provisioning watcher exited with status $watcher_status during cleanup" >&2 ;;
      esac
    fi
  fi
  exit "$status"
}
trap cleanup_dpf EXIT HUP INT TERM
VM_BIN="$VM_BIN" "$example_dir/provision-dpf.sh" &
dpf_pid=$!
"$VM_BIN" shell "$control_plane" -- \
  sudo sh -ceu '
    set -a
    . /etc/vm/environment
    set +a
    exec /usr/share/nico-local/provision-lab.sh
  '
if ! wait "$dpf_pid"; then
  dpf_pid=
  echo "DPF provisioning failed" >&2
  exit 1
fi
dpf_pid=
trap - EXIT HUP INT TERM
VM_BIN="$VM_BIN" \
KUBECTL_BIN="$example_dir/guest-kubectl.sh" KUBECONFIG=/dev/null \
  "$example_dir/verify.sh"
VM_BIN="$VM_BIN" "$example_dir/verify-dpf.sh"
