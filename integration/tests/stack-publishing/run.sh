#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
umask 077

TEST_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly TEST_DIR
# Reuse the acceptance harness's private runtime directory and process cleanup.
# shellcheck source=../../scripts/lib.sh
. "$TEST_DIR/../../scripts/lib.sh"

for required in vm vm-integration-registry python3 curl; do
  if ! command -v "$required" >/dev/null; then
    printf 'stack-publishing requires %s in PATH\n' "$required" >&2
    exit 1
  fi
done
if [[ $(uname -s) != Linux || ! -r /dev/kvm || ! -w /dev/kvm ]]; then
  printf 'stack-publishing requires a Linux test host with readable and writable /dev/kvm\n' >&2
  exit 1
fi
case $(uname -m) in
  x86_64) guest_arch=x86_64; library_arch=amd64 ;;
  aarch64 | arm64) guest_arch=aarch64; library_arch=arm64 ;;
  *) printf 'stack-publishing: unsupported host architecture\n' >&2; exit 1 ;;
esac
parent=${VM_STACK_PUBLISHING_PARENT:-library/ubuntu-26.04-$library_arch:latest}
run_dir=$(mktemp -d "${TMPDIR:-/tmp}/vm-stack-publishing.XXXXXXXX")
producer="$run_dir/producer"
consumer="$run_dir/consumer"
registry_pid=""
runtime_dir=""
daemon_started=0
readonly run_dir producer consumer

cleanup() {
  local status=$? cleanup_failed=0 state manifest
  trap - EXIT INT TERM
  if [[ "$daemon_started" == 1 ]]; then
    for state in "$consumer" "$producer"; do
      manifest="$state/vm.yaml"
      if [[ -f "$state/state/state.db" && -f "$manifest" ]]; then
        if ! vm --state-dir "$state/state" stack down --force --remove-orphans -f "$manifest"; then
          printf 'stack-publishing: failed to remove VMs in %s\n' "$state/state" >&2
          cleanup_failed=1
        fi
      fi
    done
    if ! stop_vm_daemon; then
      printf 'stack-publishing: failed to stop the test daemon\n' >&2
      cleanup_failed=1
    fi
  fi
  if [[ -n "$registry_pid" ]]; then
    if ! stop_library_test_process "$registry_pid" 'stack publishing registry'; then
      printf 'stack-publishing: failed to stop the registry\n' >&2
      cleanup_failed=1
    fi
  fi
  if [[ "$cleanup_failed" == 0 ]]; then
    if [[ -n "$runtime_dir" ]] && ! remove_vm_runtime_directory "$runtime_dir"; then
      cleanup_failed=1
    fi
    if [[ "$status" == 0 ]]; then
      if ! rm -rf -- "$run_dir"; then
        printf 'stack-publishing: failed to remove test files: %s\n' "$run_dir" >&2
        cleanup_failed=1
      fi
    else
      printf 'stack-publishing: failure logs retained in %s; test VMs were removed\n' "$run_dir" >&2
    fi
  else
    printf 'stack-publishing: cleanup incomplete; inspect %s before removing its state\n' "$run_dir" >&2
  fi
  if [[ "$cleanup_failed" != 0 ]]; then status=1; fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

install -d -m 0700 "$producer/images/node" "$consumer" "$run_dir/config" "$run_dir/registry"
cp -R "$TEST_DIR/build/." "$producer/images/node/"
python3 "$TEST_DIR/check.py" recipe "$producer/images/node/Image.pkr.hcl" "$guest_arch"
if [[ "$guest_arch" == aarch64 ]]; then
  install -d -m 0700 "$producer/images/node/firmware"
  install -m 0600 /usr/share/AAVMF/AAVMF_CODE.fd /usr/share/AAVMF/AAVMF_VARS.fd "$producer/images/node/firmware/"
fi

# Export only through the caller's matching daemon, before isolating this run.
parent_artifact=${VM_STACK_PUBLISHING_PARENT_ARTIFACT:-}
if [[ -z "$parent_artifact" ]]; then
  parent_artifact="$run_dir/parent.vmi"
  source_options=()
  if [[ -n "${VM_STACK_PUBLISHING_SOURCE_STATE_DIR:-}" ]]; then
    source_options=(--state-dir "$VM_STACK_PUBLISHING_SOURCE_STATE_DIR")
  fi
  vm "${source_options[@]}" image export --output "$parent_artifact" "$parent"
fi

runtime_dir=$(create_vm_runtime_directory)
export XDG_RUNTIME_DIR="$runtime_dir"
export XDG_CONFIG_HOME="$run_dir/config"
daemon_started=1
start_vm_daemon vm "$run_dir/daemon.log" command-only
vm --state-dir "$producer/state" image import --tag stack-publishing/parent "$parent_artifact"

registry_port=$(python3 - <<'PY'
import socket
with socket.socket() as listener:
    listener.bind(("127.0.0.1", 0))
    print(listener.getsockname()[1])
PY
)
registry_host="127.0.0.1:$registry_port"
reference="$registry_host/vm/stack-publishing:acceptance"
registry_user=stack-publishing
registry_password=local-acceptance-only
vm-integration-registry --listen "$registry_host" --storage "$run_dir/registry" \
  --username "$registry_user" --password "$registry_password" >"$run_dir/registry.log" 2>&1 &
registry_pid=$!
registry_ready=0
for ((attempt = 0; attempt < 100; attempt++)); do
  if ! kill -0 "$registry_pid" 2>/dev/null; then
    printf 'stack-publishing: registry exited before becoming ready\n' >&2
    exit 1
  fi
  if curl -fsS --user "$registry_user:$registry_password" "http://$registry_host/v2/" >/dev/null 2>&1; then
    registry_ready=1
    break
  fi
  sleep 0.1
done
if [[ "$registry_ready" != 1 ]]; then
  printf 'stack-publishing: registry did not become ready\n' >&2
  exit 1
fi
printf '%s\n' "$registry_password" | vm --state-dir "$producer/state" image login "$registry_host" \
  --username "$registry_user" --password-stdin

python3 "$TEST_DIR/check.py" render "$producer/vm.yaml" "$reference" "$guest_arch"
vm --state-dir "$producer/state" stack build -f "$producer/vm.yaml"
expected_hash=$(vm --state-dir "$producer/state" image layers "$reference" | tail -n 1)
if [[ ! "$expected_hash" =~ ^sha256:[0-9a-f]{64}$ ]]; then
  printf 'stack-publishing: invalid producer image hash: %s\n' "$expected_hash" >&2
  exit 1
fi
vm --state-dir "$producer/state" stack push -f "$producer/vm.yaml"
cp "$producer/vm.yaml" "$consumer/vm.yaml"
cmp "$producer/vm.yaml" "$consumer/vm.yaml"
test ! -e "$consumer/images"

# A consumer must not invoke Packer. Restart the owned daemon with a failing
# sentinel first in PATH, without changing the installed builder.
stop_vm_daemon
install -d -m 0700 "$run_dir/consumer-tools"
cat >"$run_dir/consumer-tools/packer" <<'SH'
#!/bin/sh
printf '%s\n' 'consumer unexpectedly invoked the image builder' >&2
printf '%s\n' invoked >"${VM_STACK_PUBLISHING_BUILD_SENTINEL:?}"
exit 99
SH
chmod 0700 "$run_dir/consumer-tools/packer"
export VM_STACK_PUBLISHING_BUILD_SENTINEL="$run_dir/consumer-invoked-packer"
export PATH="$run_dir/consumer-tools:$PATH"
start_vm_daemon vm "$run_dir/consumer-daemon.log" command-only
vm --state-dir "$consumer/state" stack validate -f "$consumer/vm.yaml"
vm --state-dir "$consumer/state" stack config -f "$consumer/vm.yaml" >"$run_dir/consumer-config.yaml"

if vm --state-dir "$consumer/state" stack up -f "$consumer/vm.yaml" --pull never >"$run_dir/missing.out" 2>"$run_dir/missing.err"; then
  printf 'stack-publishing: --pull never unexpectedly deployed a missing image\n' >&2
  exit 1
fi
vm --state-dir "$consumer/state" ps --format json | python3 -c \
  'import json, sys; machines=json.load(sys.stdin)["machines"]; assert not machines, machines'

manifest_path=/v2/vm/stack-publishing/manifests/acceptance
before=$(python3 "$TEST_DIR/check.py" requests "$run_dir/registry.log" "$manifest_path")
vm --state-dir "$consumer/state" stack up -f "$consumer/vm.yaml"
after=$(python3 "$TEST_DIR/check.py" requests "$run_dir/registry.log" "$manifest_path")
if ((after - before != 1)); then
  printf 'stack-publishing: shared image fetched %d times; expected once\n' "$((after - before))" >&2
  exit 1
fi

snapshot() {
  local directory=$1 machine
  install -d -m 0700 "$directory"
  for machine in controller worker; do
    vm --state-dir "$consumer/state" inspect "$machine" >"$directory/$machine.json"
    vm --state-dir "$consumer/state" shell "$machine" -- test -f /etc/vm-stack-publishing
  done
  python3 "$TEST_DIR/check.py" machines "$directory" "$expected_hash" "$reference"
}
snapshot "$run_dir/initial"

# Exercise explicit pull independently of the automatic acquisition path.
vm --state-dir "$consumer/state" stack down --force -f "$consumer/vm.yaml"
vm --state-dir "$consumer/state" system prune --all
if [[ -n $(vm --state-dir "$consumer/state" image list --quiet) ]]; then
  printf 'stack-publishing: consumer images remain after teardown and prune\n' >&2
  exit 1
fi
vm --state-dir "$consumer/state" stack pull -f "$consumer/vm.yaml" controller worker
pulled_hash=$(vm --state-dir "$consumer/state" image layers "$reference" | tail -n 1)
if [[ "$pulled_hash" != "$expected_hash" ]]; then
  printf 'stack-publishing: explicit pull changed image identity\n  expected: %s\n  actual: %s\n' "$expected_hash" "$pulled_hash" >&2
  exit 1
fi
stop_library_test_process "$registry_pid" 'stack publishing registry'
registry_pid=""
vm --state-dir "$consumer/state" stack up -f "$consumer/vm.yaml" --pull never
snapshot "$run_dir/offline"
vm --state-dir "$consumer/state" stack up -f "$consumer/vm.yaml"
snapshot "$run_dir/repeated"
python3 "$TEST_DIR/check.py" machines "$run_dir/repeated" "$expected_hash" "$reference" --previous "$run_dir/offline"
test ! -e "$VM_STACK_PUBLISHING_BUILD_SENTINEL"
printf 'stack-publishing: build, push, source-free up, explicit pull, and offline reuse passed for %s\n' "$expected_hash"
