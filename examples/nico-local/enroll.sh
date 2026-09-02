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
control_plane=nico-local-nico

[[ -x "$VM_BIN" ]] || {
  echo "repository-built vm is missing: $VM_BIN" >&2
  exit 1
}

"$VM_BIN" image export --flatten \
  nico-local/dpu-os --output - |
  "$VM_BIN" shell "$control_plane" -- \
    sudo /usr/local/libexec/nico-local-publish-dpu-image -
"$VM_BIN" shell "$control_plane" -- \
  sudo /usr/share/nico-local/provision-lab.sh

VM_BIN="$VM_BIN" "$example_dir/start-power-controller.sh"
VM_BIN="$VM_BIN" KUBECTL_BIN="$example_dir/guest-kubectl.sh" KUBECONFIG=/dev/null \
  "$example_dir/verify.sh"
