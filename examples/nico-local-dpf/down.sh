#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$example_dir/topology.sh"
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$(command -v vm || true)}
stop_power_controller=${NICO_LOCAL_STOP_POWER_CONTROLLER_COMMAND:-$example_dir/stop-power-controller.sh}

if ! "$stop_power_controller"; then
  echo "warning: failed to stop the legacy NICo-local power controller; continuing with stack removal" >&2
fi
if "$VM_BIN" shell nico-local-dpf-nico -- \
    sudo test -x /usr/share/nico-local/detach-nico.sh >/dev/null 2>&1; then
  if ! "$VM_BIN" shell nico-local-dpf-nico -- \
      sudo env \
        KUBECTL_BIN=/snap/microk8s/current/kubectl \
        KUBECONFIG=/var/snap/microk8s/current/credentials/client.config \
        /usr/share/nico-local/detach-nico.sh; then
    echo "warning: failed to detach NICo-local guest resources; continuing with stack removal" >&2
  fi
fi
"$VM_BIN" stack down --force --remove-orphans -f "$stack_file"
if [ "$stack_file" = "$example_dir/output/stack.yaml" ]; then
  rm -- "$stack_file"
fi
