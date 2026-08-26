#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly INTEGRATION_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
readonly REPOSITORY_DIR="$(cd -- "$INTEGRATION_DIR/.." && pwd)"
readonly LAUNCHER_IMAGE="${VM_INTEGRATION_LAUNCHER_IMAGE:-vm-integration-launcher:dev}"
readonly DEFAULT_INTEGRATION_BASES="debian-13 ubuntu-22.04 ubuntu-24.04 ubuntu-26.04 rocky-10.2"
readonly DEFAULT_INTEGRATION_TESTS="simple-pxe power-control dynamic-network-attachments network-export stack-network-link network-pairing network-pairing-multihost registry-transfer release-install"
readonly LIBRARY_INTEGRATION_TESTS="library-images"
readonly LIBRARY_IMAGE_TAGS="library/ubuntu-26.04-amd64 library/ubuntu-26.04-arm64 library/dhcp library/dpu library/nat library/pxe"

integration_bases() {
  local -a bases
  read -r -a bases \
    <<<"${VM_INTEGRATION_BASES:-$DEFAULT_INTEGRATION_BASES}"
  printf '%s\n' "${bases[@]}"
}

integration_tests() {
  local -a tests
  read -r -a tests \
    <<<"${VM_INTEGRATION_TESTS:-$DEFAULT_INTEGRATION_TESTS}"
  printf '%s\n' "${tests[@]}"
}

integration_test_definitions() {
  local definition
  for definition in "$INTEGRATION_DIR"/tests/*; do
    [[ -d "$definition" ]] || continue
    basename "$definition"
  done | sort
}

integration_test_selected() {
  local selected
  while IFS= read -r selected; do
    if [[ "$selected" == "$1" ]]; then
      return 0
    fi
  done < <(integration_tests)
  return 1
}

validate_run_id() {
  local run_id=$1
  if [[ ! "$run_id" =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$ ]]; then
    printf 'Invalid integration run ID: %s\n' "$run_id" >&2
    return 1
  fi
}

test_runs_in_launcher() {
  [[ -f "$INTEGRATION_DIR/tests/$1/l1-topology" ]]
}

require_file() {
  local path=$1
  if [[ ! -f "$path" ]]; then
    printf 'Required file is missing: %s\n' "$path" >&2
    return 1
  fi
}

require_directory() {
  local path=$1
  if [[ ! -d "$path" ]]; then
    printf 'Required directory is missing: %s\n' "$path" >&2
    return 1
  fi
}

require_command() {
  local name=$1
  if ! command -v "$name" >/dev/null 2>&1; then
    printf 'Required command is unavailable: %s\n' "$name" >&2
    return 1
  fi
}

validate_test_definition() {
  local test=$1
  [[ "$test" =~ ^[a-z0-9][a-z0-9.-]*$ ]] || {
    printf 'Invalid integration test name: %s\n' "$test" >&2
    return 1
  }
  require_directory "$INTEGRATION_DIR/tests/$test"
  require_file "$INTEGRATION_DIR/tests/$test/vm.yaml"
  require_file "$INTEGRATION_DIR/tests/$test/setup.sh"
  require_file "$INTEGRATION_DIR/tests/$test/validate.sh"
  require_file "$INTEGRATION_DIR/tests/$test/destroy.sh"
}

validate_selection() {
  local base test
  local -a bases tests
  mapfile -t bases < <(integration_bases)
  mapfile -t tests < <(integration_tests)
  for base in "${bases[@]}"; do
    [[ "$base" =~ ^[a-z0-9][a-z0-9.-]*$ ]] || { printf 'Invalid integration base name: %s\n' "$base" >&2; return 1; }
    require_directory "$INTEGRATION_DIR/roots/$base"
    require_file "$INTEGRATION_DIR/roots/$base/Image.pkr.hcl"
    require_directory "$INTEGRATION_DIR/bases/$base"
    require_file "$INTEGRATION_DIR/bases/$base/Image.pkr.hcl"
    require_file "$INTEGRATION_DIR/bases/$base/vm.yaml"
  done
  for test in "${tests[@]}"; do
    validate_test_definition "$test"
  done
}

docker_config_directory() {
  if [[ -n "${DOCKER_CONFIG:-}" ]]; then
    printf '%s\n' "$DOCKER_CONFIG"
    return
  fi
  printf '%s/.docker\n' "${HOME:?HOME is not set}"
}

container_arguments() {
  local docker_config kvm_group vsock_group
  docker_config=$(docker_config_directory)
  printf '%s\0' run --rm --privileged --security-opt apparmor=unconfined
  if [[ -e /dev/kvm ]]; then
    kvm_group=$(stat -c '%g' /dev/kvm)
    printf '%s\0' --group-add "$kvm_group"
  fi
  if [[ -e /dev/vhost-vsock ]]; then
    vsock_group=$(stat -c '%g' /dev/vhost-vsock)
    if [[ "${vsock_group:-}" != "${kvm_group:-}" ]]; then
      printf '%s\0' --group-add "$vsock_group"
    fi
  fi
  printf '%s\0' \
    --env VM_INTEGRATION_CONTAINER=1 \
    --env NVCR_REPOSITORY="${NVCR_REPOSITORY:-}" \
    --env VM_INTEGRATION_TAG="${VM_INTEGRATION_TAG:-}" \
    --env VM_INTEGRATION_LIBRARY_TAG="${VM_INTEGRATION_LIBRARY_TAG:-}" \
    --env VM_INTEGRATION_LIBRARY_STATE_DIR="${VM_INTEGRATION_LIBRARY_STATE_DIR:-}" \
    --env VM_INTEGRATION_BASES="${VM_INTEGRATION_BASES:-}" \
    --env VM_INTEGRATION_TESTS="${VM_INTEGRATION_TESTS:-}" \
    --env VM_INTEGRATION_USE_LOCAL="${VM_INTEGRATION_USE_LOCAL:-}" \
    --env VM_INTEGRATION_KEEP_FAILED="${VM_INTEGRATION_KEEP_FAILED:-}" \
    --env VM_INTEGRATION_PACKER_LOG="${VM_INTEGRATION_PACKER_LOG:-}" \
    --env VM_INTEGRATION_PUSH_REPLACE="${VM_INTEGRATION_PUSH_REPLACE:-}" \
    --env VM_INTEGRATION_RUN_ID="${VM_INTEGRATION_RUN_ID:-}" \
    --env VM_INTEGRATION_ACCELERATION="${VM_INTEGRATION_ACCELERATION:-}" \
    --env VM_INTEGRATION_SOURCE_REVISION="${VM_INTEGRATION_SOURCE_REVISION:-${GITHUB_SHA:-unknown}}" \
    --volume "$REPOSITORY_DIR:$REPOSITORY_DIR" \
    --volume "$INTEGRATION_DIR/.work/cache/packer:/home/runner/.cache/packer" \
    --volume "$INTEGRATION_DIR/.work/cache/packer-config:/home/runner/.config/packer" \
    --workdir "$REPOSITORY_DIR"
  if [[ -d "$docker_config" ]]; then
    printf '%s\0' --volume "$docker_config:/home/runner/.docker:ro"
  fi
  printf '%s\0' "$LAUNCHER_IMAGE"
}

run_in_launcher() {
  local -a arguments=()
  install -d -m 0700 \
    "$INTEGRATION_DIR/.work/cache/packer" \
    "$INTEGRATION_DIR/.work/cache/packer-config"
  while IFS= read -r -d '' argument; do
    arguments+=("$argument")
  done < <(container_arguments)
  exec docker "${arguments[@]}" "$@"
}

start_vm_daemon() {
  local vm_binary=$1 log_path=$2
  install -d -m 0700 "$XDG_RUNTIME_DIR"
  "$vm_binary" daemon --command-only >"$log_path" 2>&1 &
  VM_INTEGRATION_DAEMON_PID=$!
  export VM_INTEGRATION_DAEMON_PID
  local socket_path="$XDG_RUNTIME_DIR/vm/daemon.sock"
  for _ in $(seq 1 100); do
    if [[ -S "$socket_path" ]]; then
      return
    fi
    if ! kill -0 "$VM_INTEGRATION_DAEMON_PID" 2>/dev/null; then
      printf 'vm daemon exited before creating %s\n' "$socket_path" >&2
      sed -n '1,200p' "$log_path" >&2
      return 1
    fi
    sleep 0.1
  done
  printf 'vm daemon did not create %s\n' "$socket_path" >&2
  return 1
}

stop_vm_daemon() {
  if [[ -n "${VM_INTEGRATION_DAEMON_PID:-}" ]] \
      && kill -0 "$VM_INTEGRATION_DAEMON_PID" 2>/dev/null; then
    kill "$VM_INTEGRATION_DAEMON_PID" 2>/dev/null || true
    wait "$VM_INTEGRATION_DAEMON_PID" 2>/dev/null || true
  fi
}

ensure_vm_identity() {
  local state_dir=$1 identity_dir="$1/ssh"
  if [[ -f "$identity_dir/identity" && -f "$identity_dir/identity.pub" ]]; then
    return
  fi
  if [[ -e "$identity_dir/identity" || -e "$identity_dir/identity.pub" ]]; then
    printf 'Managed SSH identity is incomplete in %s\n' "$identity_dir" >&2
    return 1
  fi
  install -d -m 0700 "$identity_dir"
  ssh-keygen -q -t ed25519 -N '' -C vm-managed -f "$identity_dir/identity"
  chmod 0600 "$identity_dir/identity"
  chmod 0644 "$identity_dir/identity.pub"
}

local_l1_tag() {
  printf 'integration/l1-%s\n' "$1"
}

local_root_tag() {
  printf 'integration/root-%s\n' "$1"
}

base_version() {
  printf '%s\n' "${1#*-}"
}

remote_l1_reference() {
  local base=$1
  : "${NVCR_REPOSITORY:?NVCR_REPOSITORY must name the NVCR repository}"
  : "${VM_INTEGRATION_TAG:?VM_INTEGRATION_TAG must name an image tag}"
  printf '%s/%s:%s\n' "${NVCR_REPOSITORY%/}" "$base" "$VM_INTEGRATION_TAG"
}

remote_library_reference() {
  local image=$1
  : "${NVCR_REPOSITORY:?NVCR_REPOSITORY must name the NVCR repository}"
  : "${VM_INTEGRATION_LIBRARY_TAG:?VM_INTEGRATION_LIBRARY_TAG must name an immutable library image tag}"
  case "$image" in
    library/*) ;;
    *)
      printf 'Invalid reusable-library image tag: %s\n' "$image" >&2
      return 1
      ;;
  esac
  printf '%s/library/%s:%s\n' \
    "${NVCR_REPOSITORY%/}" "${image#library/}" "$VM_INTEGRATION_LIBRARY_TAG"
}
