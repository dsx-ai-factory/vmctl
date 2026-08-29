#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly IMAGE_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly REPOSITORY_DIR="$(cd -- "$IMAGE_DIR/../../.." && pwd)"
readonly VM_BINARY="${VM_LIBRARY_BUILD_VM_BINARY:-$REPOSITORY_DIR/build/bin/vm}"
readonly STATE_DIR="${VM_LIBRARY_BUILD_STATE_DIR:-$REPOSITORY_DIR/.state}"
readonly DPU_REFERENCE="${VM_LIBRARY_BUILD_DPU_REFERENCE:-}"
readonly BOOTSTRAP_STACK="$IMAGE_DIR/bootstrap.vm.yaml"
readonly DPU_INPUT_DIR="$IMAGE_DIR/dpu-input"
readonly OUTPUT_DIR="$IMAGE_DIR/output"
readonly DPU_VMI="$OUTPUT_DIR/dpu-image.vmi"

[[ -x "$VM_BINARY" ]] || {
  printf 'NICo lab build input requires the repository-built vm CLI.\n' >&2
  printf '  expected executable: %s\n' "$VM_BINARY" >&2
  exit 1
}

vm() {
  "$VM_BINARY" --state-dir "$STATE_DIR" "$@"
}

install -d -m 0700 "$OUTPUT_DIR"
work_dir=$(mktemp -d "$OUTPUT_DIR/.dpu-input.XXXXXX")
site_root="$work_dir/forge-root.pem"
scout_binary="$work_dir/forge-scout"
bootstrap_up=false

cleanup() {
  local command_result=$? cleanup_result=0
  trap - EXIT HUP INT TERM
  if [[ "$bootstrap_up" == true ]]; then
    if ! vm stack down --force --remove-orphans -f "$BOOTSTRAP_STACK"; then
      printf 'warning: failed to remove the NICo lab build-input control plane\n' >&2
      cleanup_result=1
    fi
  fi
  case "$work_dir" in
    "$OUTPUT_DIR"/.dpu-input.*) rm -rf -- "$work_dir" ;;
    *)
      printf 'Refusing unsafe NICo lab build-input cleanup: %s\n' "$work_dir" >&2
      cleanup_result=1
      ;;
  esac
  if [[ "$command_result" == 0 && "$cleanup_result" != 0 ]]; then
    command_result=$cleanup_result
  fi
  exit "$command_result"
}
trap cleanup EXIT HUP INT TERM

if [[ -n "$DPU_REFERENCE" ]]; then
  vm image pull --tag library/dpu "$DPU_REFERENCE"
else
  vm image layers library/dpu >/dev/null || {
    printf 'NICo lab DPU build input is unavailable.\n' >&2
    printf '  expected local image: library/dpu\n' >&2
    printf '  hint: build or pull library/dpu before building library/nico-lab\n' >&2
    exit 1
  }
fi
vm image layers library/nico >/dev/null || {
  printf 'NICo lab control-plane build input is unavailable.\n' >&2
  printf '  expected local image: library/nico\n' >&2
  printf '  hint: build or pull the declared parent before building library/nico-lab\n' >&2
  exit 1
}

identity_file="$STATE_DIR/ssh/identity.pub"
[[ -s "$identity_file" ]] || {
  printf 'NICo lab build-input SSH identity is missing.\n' >&2
  printf '  expected public key: %s\n' "$identity_file" >&2
  exit 1
}
export VM_LIBRARY_BUILD_SSH_AUTHORIZED_KEY
VM_LIBRARY_BUILD_SSH_AUTHORIZED_KEY=$(tr -d '\n' <"$identity_file")

vm stack up -f "$BOOTSTRAP_STACK"
bootstrap_up=true
vm shell nico-lab-build-input -- \
  sudo /snap/bin/microk8s kubectl -n cert-manager get secret site-root \
    -o 'go-template={{index .data "tls.crt" | base64decode}}' >"$site_root"
vm shell nico-lab-build-input -- \
  sudo cat /usr/share/nico/forge-scout >"$scout_binary"
[[ -s "$site_root" ]] || {
  printf 'NICo lab site root export is empty.\n' >&2
  exit 1
}
[[ -s "$scout_binary" ]] || {
  printf 'NICo lab Scout export is empty.\n' >&2
  exit 1
}
chmod 0600 "$site_root"
chmod 0700 "$scout_binary"
vm stack down --force --remove-orphans -f "$BOOTSTRAP_STACK"
bootstrap_up=false

PKR_VAR_nico_forge_root_ca="$site_root" \
PKR_VAR_nico_scout_binary="$scout_binary" \
  vm image build -t nico-lab/dpu-input "$DPU_INPUT_DIR"

rm -f -- "$DPU_VMI"
vm image export nico-lab/dpu-input --output "$DPU_VMI" >/dev/null
[[ -s "$DPU_VMI" ]] || {
  printf 'NICo lab DPU build input export is empty.\n' >&2
  printf '  expected artifact: %s\n' "$DPU_VMI" >&2
  exit 1
}
