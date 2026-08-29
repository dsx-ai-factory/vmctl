#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

"$example_dir/stop-power-controller.sh"
if "$VM_BIN" --state-dir "$STATE_DIR" shell nico-local-nico -- \
    sudo test -x /usr/share/nico-local/detach-nico.sh >/dev/null 2>&1; then
  "$VM_BIN" --state-dir "$STATE_DIR" shell nico-local-nico -- \
    sudo env \
      KUBECTL_BIN=/snap/microk8s/current/kubectl \
      KUBECONFIG=/var/snap/microk8s/current/credentials/client.config \
      /usr/share/nico-local/detach-nico.sh
fi
"$VM_BIN" --state-dir "$STATE_DIR" stack down --force --remove-orphans -f "$example_dir/vm.yaml"
"$VM_BIN" --state-dir "$STATE_DIR" stack down --force --remove-orphans \
  -f "$example_dir/control-plane.vm.yaml"
"$VM_BIN" --state-dir "$STATE_DIR" stack down --force --remove-orphans \
  -f "$example_dir/nico-bootstrap.vm.yaml"
