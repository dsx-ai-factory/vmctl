#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -le 1 ]] || {
  echo "usage: $0 [NICO_VERSION]" >&2
  exit 2
}

example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
source "$repo_root/library/bmc/bmc-mock/source.env"
source "$example_dir/host-platform.sh"
nico_local_select_host_platform
default_nico_version=$BMC_MOCK_UPSTREAM_COMMIT
nico_version_explicit=false
if [[ "$#" -eq 1 ]]; then
  nico_version=$1
  nico_version_explicit=true
elif [[ -n ${NICO_VERSION+x} ]]; then
  nico_version=$NICO_VERSION
  nico_version_explicit=true
else
  nico_version=$default_nico_version
fi
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
reuse_images=${NICO_LOCAL_REUSE_IMAGES:-false}
bootstrap_control_plane=nico-local-bootstrap
bootstrap_stack=$example_dir/nico-bootstrap.vm.yaml

case "$reuse_images" in
  true|false) ;;
  *) echo "NICO_LOCAL_REUSE_IMAGES must be true or false" >&2; exit 2 ;;
esac
case "$nico_version" in
  [A-Za-z0-9]*) ;;
  *) echo "NICo version must be a tag name or full lowercase commit SHA" >&2; exit 2 ;;
esac
case "$nico_version" in
  *[!A-Za-z0-9._-]*|*..*|*.lock|*.)
    echo "NICo version must be a tag name or full lowercase commit SHA" >&2
    exit 2
    ;;
esac
if [[ ${#nico_version} -gt 128 ]]; then
  echo "NICo version must be a tag name or full lowercase commit SHA" >&2
  exit 2
fi
if [[ "$reuse_images" == true && "$nico_version_explicit" == true ]]; then
  echo "an explicit NICo version cannot be used with NICO_LOCAL_REUSE_IMAGES=true" >&2
  exit 2
fi
[[ -x "$VM_BIN" ]] || {
  echo "repository-built vm is missing: $VM_BIN" >&2
  exit 1
}

"$VM_BIN" setup

if [[ "$reuse_images" == false ]]; then
  "$repo_root/scripts/require-library-kvm.sh"
  "$VM_BIN" image build \
    -t library/ubuntu-26.04-amd64:latest "$repo_root/library/roots/ubuntu-26.04-amd64/build"
  "$VM_BIN" image build \
    -t library/nico-deps:latest "$repo_root/library/nico/deps/build"
  PKR_VAR_nico_version="$nico_version" \
    "$VM_BIN" image build \
      -t library/nico-images:latest "$repo_root/library/nico/images/build"
  "$VM_BIN" image build \
    -t library/nico:latest "$repo_root/library/nico/control-plane/build"

  input_dir=${NICO_LOCAL_INPUT_DIR:-}
  remove_input_dir=false
  if [[ -z "$input_dir" ]]; then
    input_dir=$(mktemp -d)
    remove_input_dir=true
  else
    install -d -m 0700 "$input_dir"
  fi
  scout_binary=$(mktemp "$input_dir/.forge-scout.XXXXXX")
  bootstrap_up=false
  cleanup_build_inputs() {
    if [[ "$bootstrap_up" == true ]]; then
      "$VM_BIN" stack down --force --remove-orphans \
        -f "$bootstrap_stack" ||
        echo "warning: failed to remove NICo bootstrap control plane" >&2
    fi
    for path in "$scout_binary"; do
      case "$path" in
        "$input_dir"/.forge-scout.*)
          rm -f -- "$path" ||
            echo "warning: failed to remove temporary NICo Scout input: $path" >&2
          ;;
        *) echo "refusing unsafe NICo input cleanup: $path" >&2 ;;
      esac
    done
    if [[ "$remove_input_dir" == true ]]; then
      rmdir -- "$input_dir" ||
        echo "warning: failed to remove temporary NICo input directory: $input_dir" >&2
    fi
  }
  cleanup_build_failure() {
    status=$?
    trap - EXIT HUP INT TERM
    cleanup_build_inputs
    exit "$status"
  }
  trap cleanup_build_failure EXIT HUP INT TERM

  "$VM_BIN" stack up -f "$bootstrap_stack"
  bootstrap_up=true
  "$VM_BIN" shell "$bootstrap_control_plane" -- \
    sudo cat /usr/share/nico/forge-scout >"$scout_binary"
  [[ -s "$scout_binary" ]] || { echo "NICo Scout export is empty" >&2; exit 1; }
  chmod 0700 "$scout_binary"
  "$VM_BIN" stack down --force --remove-orphans \
    -f "$bootstrap_stack"
  bootstrap_up=false

  export PKR_VAR_nico_scout_binary=$scout_binary
  "$repo_root/library/bmc/build-inputs.sh"
  "$VM_BIN" image build \
    -t library/bmc:latest "$repo_root/library/bmc/build"
  "$VM_BIN" image build \
    -t library/ubuntu-26.04-arm64:latest "$repo_root/library/roots/ubuntu-26.04-arm64/build"
  "$repo_root/library/dpu/build-inputs.sh"
  "$VM_BIN" image build \
    -t library/dpu:latest "$repo_root/library/dpu/build"
  "$VM_BIN" image build \
    -t nico-local/dpu-os "$example_dir/dpu"
  "$VM_BIN" image build \
    -t nico-local/control-plane:latest "$repo_root/library/nico/lab"
  PKR_VAR_nico_host_arch="$NICO_LOCAL_HOST_ARCH" \
    "$VM_BIN" stack build -f "$example_dir/vm.yaml"

  trap - EXIT HUP INT TERM
  cleanup_build_inputs
fi

[[ -r "$NICO_LOCAL_HOST_FIRMWARE" ]] || {
  echo "NICo-local host firmware is unavailable: $NICO_LOCAL_HOST_FIRMWARE" >&2
  exit 1
}
install -d -m 0755 "$example_dir/host/output"
ln -sfn -- "$NICO_LOCAL_HOST_FIRMWARE" \
  "$example_dir/host/output/host-firmware.fd"

"$VM_BIN" stack up -f "$example_dir/vm.yaml"

# Minting a token proves that Keycloak is serving its issuer metadata. Restart
# REST after that boundary so a boot-time Keycloak race cannot leave it without
# the issuer, then use the host-published REST endpoint for all preparation.
VM_BIN="$VM_BIN" "$example_dir/get-token.sh" >/dev/null
VM_BIN="$VM_BIN" "$example_dir/guest-kubectl.sh" rollout restart \
    deployment/nico-rest-api -n nico-rest >/dev/null
VM_BIN="$VM_BIN" "$example_dir/guest-kubectl.sh" rollout status \
    deployment/nico-rest-api -n nico-rest --timeout=15m

VM_BIN="$VM_BIN" "$example_dir/get-token.sh" |
  NICO_REST_TOKEN_FILE=- \
  NICO_REST_URL=http://127.0.0.1:18388/v2/org/ncx/nico \
    "$repo_root/library/nico/lab/wait-rest-api.sh"
VM_BIN="$VM_BIN" "$example_dir/get-token.sh" |
  NICO_REST_TOKEN_FILE=- \
  NICO_REST_URL=http://127.0.0.1:18388/v2/org/ncx/nico \
    "$repo_root/library/nico/lab/configure-example.sh"

printf 'NICo control plane and target machines are running; Expected Machines are registered.\n'
