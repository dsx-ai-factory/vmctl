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
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
reuse_images=${NICO_LOCAL_REUSE_IMAGES:-false}
control_plane=nico-local-nico
bmc_registry=192.168.50.1:32000/nico
. "$example_dir/select-instances.sh"
nico_local_select_instances
export NICO_LOCAL_DPU_NUMBERS

selected_stack=$(mktemp "${TMPDIR:-/tmp}/nico-local-selected.XXXXXX.yaml")
trap 'rm -f "$selected_stack"' EXIT HUP INT TERM
"$example_dir/render-selected-stack.sh" >"$selected_stack"

[[ -x "$VM_BIN" ]] || {
  echo "repository-built vm is missing: $VM_BIN" >&2
  exit 1
}
case "$reuse_images" in
  true|false) ;;
  *) echo "NICO_LOCAL_REUSE_IMAGES must be true or false" >&2; exit 2 ;;
esac

"$VM_BIN" setup
for attempt in $(seq 1 30); do
  if "$VM_BIN" --state-dir "$STATE_DIR" list -q >/dev/null 2>&1; then
    break
  fi
  if [[ "$attempt" -eq 30 ]]; then
    echo "vm daemon did not become ready after setup" >&2
    exit 1
  fi
  sleep 1
done

if [[ "$reuse_images" == false ]]; then
  for image in \
      ubuntu-26.04-amd64 \
      nico-deps \
      nico-images \
      nico \
      bmc \
      ubuntu-26.04-arm64 \
      dpu \
      nico-lab; do
    bash "$repo_root/scripts/build-local-library.sh" \
      "$VM_BIN" "$STATE_DIR" "$image"
  done

  export PKR_VAR_nico_bmc_image="$bmc_registry/bmc-mock:nico-local"
  "$VM_BIN" --state-dir "$STATE_DIR" stack build -f "$example_dir/vm.yaml"
fi

"$VM_BIN" --state-dir "$STATE_DIR" stack up \
  -f "$example_dir/control-plane.vm.yaml"
"$VM_BIN" --state-dir "$STATE_DIR" shell "$control_plane" -- \
  sudo env NICO_LOCAL_DPU_NUMBERS="$NICO_LOCAL_DPU_NUMBERS" \
    /usr/share/nico-local/provision-lab.sh

VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" \
  "$example_dir/start-power-controller.sh"
"$VM_BIN" --state-dir "$STATE_DIR" stack validate -f "$selected_stack"
"$VM_BIN" --state-dir "$STATE_DIR" stack up -f "$selected_stack"
VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" \
  "$example_dir/pxe-boot-dpus.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" \
KUBECTL_BIN="$example_dir/guest-kubectl.sh" KUBECONFIG=/dev/null \
  "$example_dir/verify.sh"
