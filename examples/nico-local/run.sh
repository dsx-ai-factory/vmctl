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
registry=192.168.49.250:32000/nico

[[ -x "$VM_BIN" ]] || {
  echo "repository-built vm is missing: $VM_BIN" >&2
  exit 1
}
case "$reuse_images" in
  true|false) ;;
  *) echo "NICO_LOCAL_REUSE_IMAGES must be true or false" >&2; exit 2 ;;
esac

"$VM_BIN" setup

if [[ "$reuse_images" == false ]]; then
  "$VM_BIN" --state-dir "$STATE_DIR" image build \
    -t library/ubuntu-26.04-amd64 "$repo_root/library/roots/ubuntu-26.04-amd64"
  "$VM_BIN" --state-dir "$STATE_DIR" image build \
    -t library/nico-deps "$repo_root/library/nico-deps"
  "$VM_BIN" --state-dir "$STATE_DIR" image build \
    -t library/nico-images "$repo_root/library/nico-images"
  "$VM_BIN" --state-dir "$STATE_DIR" image build \
    -t library/nico "$repo_root/library/nico"
  "$VM_BIN" --state-dir "$STATE_DIR" stack build \
    -f "$example_dir/control-plane.vm.yaml"
fi
"$VM_BIN" --state-dir "$STATE_DIR" stack up \
  -f "$example_dir/control-plane.vm.yaml"

input_dir=${NICO_LOCAL_INPUT_DIR:-$STATE_DIR/nico-local-inputs}
install -d -m 0700 "$input_dir"
site_root=$(mktemp "$input_dir/.forge-root.XXXXXX.pem")
scout_binary=$(mktemp "$input_dir/.forge-scout.XXXXXX")
cleanup_inputs() {
  status=$?
  trap - EXIT HUP INT TERM
  for path in "$site_root" "$scout_binary"; do
    case "$path" in
      "$input_dir"/.forge-root.*.pem|"$input_dir"/.forge-scout.*) rm -f -- "$path" ;;
      *) echo "refusing unsafe NICo input cleanup: $path" >&2 ;;
    esac
  done
  exit "$status"
}
trap cleanup_inputs EXIT HUP INT TERM

"$VM_BIN" --state-dir "$STATE_DIR" shell "$control_plane" -- \
  sudo /snap/bin/microk8s kubectl -n cert-manager get secret site-root \
    -o 'go-template={{index .data "tls.crt" | base64decode}}' >"$site_root"
"$VM_BIN" --state-dir "$STATE_DIR" shell "$control_plane" -- \
  sudo cat /usr/share/nico/forge-scout >"$scout_binary"
[[ -s "$site_root" ]] || { echo "NICo site root exported empty" >&2; exit 1; }
[[ -s "$scout_binary" ]] || { echo "NICo Scout export is empty" >&2; exit 1; }
chmod 0600 "$site_root"
chmod 0700 "$scout_binary"

export PKR_VAR_nico_forge_root_ca=$site_root
export PKR_VAR_nico_scout_binary=$scout_binary
export PKR_VAR_nico_bmc_image="$registry/bmc-mock:nico-local"
export PKR_VAR_nico_dpu_agent_image="$registry/forge-dpu-agent:nico-local"
export PKR_VAR_nico_dhcp_server_image="$registry/forge-dhcp-server:nico-local"

if [[ "$reuse_images" == false ]]; then
  "$repo_root/library/bmc/build-inputs.sh"
  "$VM_BIN" --state-dir "$STATE_DIR" image build \
    -t library/bmc "$repo_root/library/bmc"
  "$VM_BIN" --state-dir "$STATE_DIR" image build \
    -t library/ubuntu-26.04-arm64 "$repo_root/library/roots/ubuntu-26.04-arm64"
  "$repo_root/library/dpu/build-inputs.sh"
  "$VM_BIN" --state-dir "$STATE_DIR" image build \
    -t library/dpu "$repo_root/library/dpu"
  "$VM_BIN" --state-dir "$STATE_DIR" image build \
    -t nico-local/dpu-os "$example_dir/dpu"
  "$VM_BIN" --state-dir "$STATE_DIR" stack build -f "$example_dir/vm.yaml"
fi

VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" \
  "$example_dir/build-pxe-artifacts.sh"
"$VM_BIN" --state-dir "$STATE_DIR" shell "$control_plane" -- \
  sudo /usr/share/nico-local/provision-lab.sh

VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" \
  "$example_dir/start-power-controller.sh"
"$VM_BIN" --state-dir "$STATE_DIR" stack up -f "$example_dir/vm.yaml"
VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" \
KUBECTL_BIN="$example_dir/guest-kubectl.sh" KUBECONFIG=/dev/null \
  "$example_dir/verify.sh"

trap - EXIT HUP INT TERM
cleanup_inputs
