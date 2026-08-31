#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly SCRIPT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly SKILL_DIR=$(cd -- "$SCRIPT_DIR/.." && pwd)
readonly RECIPE="$SKILL_DIR/assets/Image.pkr.hcl"
readonly DEFAULT_IMAGE_TAG='agent/vmctl-ubuntu-26.04-200g:latest'
readonly MINIMUM_ROOT_BYTES=214748364800

usage() {
  printf '%s\n' \
    'usage: deploy.sh <up|down> --client PATH --state-dir PATH [--name NAME] [--image-tag TAG]' \
    '' \
    'Launch or remove the Ubuntu 26.04 vmctl test host with at least 200 GiB of root space.'
}

fail() {
  printf 'deploy-vmctl-vm: %s\n' "$1" >&2
  exit 1
}

[[ $# -gt 0 ]] || { usage >&2; exit 2; }
if [[ $1 == -h || $1 == --help ]]; then
  usage
  exit 0
fi
action=$1
shift

client=''
state_dir=''
name='agent-vmctl-nested'
image_tag=$DEFAULT_IMAGE_TAG

while [[ $# -gt 0 ]]; do
  case "$1" in
    --client)
      [[ $# -ge 2 ]] || fail '--client requires a path'
      client=$2
      shift 2
      ;;
    --state-dir)
      [[ $# -ge 2 ]] || fail '--state-dir requires a path'
      state_dir=$2
      shift 2
      ;;
    --name)
      [[ $# -ge 2 ]] || fail '--name requires a value'
      name=$2
      shift 2
      ;;
    --image-tag)
      [[ $# -ge 2 ]] || fail '--image-tag requires a value'
      image_tag=$2
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      fail "unknown argument: $1"
      ;;
  esac
done

[[ $action == up || $action == down ]] || fail "unknown action: $action"
[[ -n $client ]] || fail '--client is required'
[[ -n $state_dir ]] || fail '--state-dir is required'
[[ $client == /* ]] || fail '--client must be an absolute path'
[[ $state_dir == /* ]] || fail '--state-dir must be an absolute path'
[[ -x $client ]] || fail "client is not executable: $client"
[[ $name =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]*$ ]] || fail 'name contains unsupported characters'
[[ $image_tag =~ ^[a-zA-Z0-9][a-zA-Z0-9_./:+-]*$ ]] || fail 'image tag contains unsupported characters'
[[ -f $RECIPE ]] || fail "support image recipe is missing: $RECIPE"

deploy_dir="$state_dir/deploy-vmctl-vm"
stack_file="$deploy_dir/$name.yaml"
install -d -m 0700 -- "$deploy_dir"

write_stack() {
  umask 077
  {
    printf '%s\n' 'version: "0.3"'
    printf 'name: %s-outer\n\n' "$name"
    printf '%s\n' 'vms:'
    printf '  %s:\n' "$name"
    printf '    image: %s\n' "$image_tag"
    printf '%s\n' \
      '    accelerator: kvm' \
      '    cpu_model: host' \
      '    cpus: 8' \
      '    memory_mib: 16384' \
      '    allow_egress: true' \
      '    wait_ready: true' \
      '    ready_timeout: 10m'
  } >"$stack_file"
}

if [[ $action == down ]]; then
  [[ -f $stack_file ]] || fail "stack file was not found: $stack_file"
  "$client" --state-dir "$state_dir" stack down --force -f "$stack_file"
  exit 0
fi

[[ -c /dev/kvm ]] || fail '/dev/kvm is unavailable on the host'
[[ -r /dev/kvm && -w /dev/kvm ]] || fail '/dev/kvm is not readable and writable on the host'

# This also verifies that the selected client can communicate with the daemon.
image_list=$("$client" --state-dir "$state_dir" image list)
if ! awk -v tag="$image_tag" 'NR > 1 && $2 == tag { found = 1 } END { exit !found }' <<<"$image_list"; then
  build_dir=$(mktemp -d)
  cleanup_build_dir() {
    [[ -n ${build_dir:-} && -d $build_dir ]] || return 0
    find "$build_dir" -depth -delete
  }
  trap cleanup_build_dir EXIT
  install -m 0644 -- "$RECIPE" "$build_dir/Image.pkr.hcl"
  install -m 0755 -- "$SKILL_DIR/assets/provision.sh" "$build_dir/provision.sh"
  "$client" --state-dir "$state_dir" image build -t "$image_tag" "$build_dir"
fi

write_stack
"$client" --state-dir "$state_dir" stack validate -f "$stack_file"
"$client" --state-dir "$state_dir" stack up -f "$stack_file"

"$client" --state-dir "$state_dir" shell "$name" -- \
  env MINIMUM_ROOT_BYTES="$MINIMUM_ROOT_BYTES" sh -ceu '
    . /etc/os-release
    test "$ID" = ubuntu
    test "$VERSION_ID" = 26.04
    test -c /dev/kvm
    grep -Eq "(^|[[:space:]])(vmx|svm)([[:space:]]|$)" /proc/cpuinfo
    set -- $(df -B1 --output=size /)
    root_bytes=$2
    test "$root_bytes" -ge "$MINIMUM_ROOT_BYTES"
  '

printf 'outer VM ready: %s\nstack file: %s\n' "$name" "$stack_file"
