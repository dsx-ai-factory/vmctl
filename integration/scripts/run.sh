#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

if [[ "${VM_INTEGRATION_CONTAINER:-}" != 1 ]]; then
  require_command docker
  run_in_launcher "$REPOSITORY_DIR/integration/scripts/run.sh"
fi

require_file "$REPOSITORY_DIR/build/bin/vm"
validate_selection
if [[ "${VM_INTEGRATION_USE_LOCAL:-}" != 1 ]]; then
  : "${NVCR_REPOSITORY:?NVCR_REPOSITORY must name the NVCR repository}"
  : "${VM_INTEGRATION_TAG:?VM_INTEGRATION_TAG must be an immutable image tag}"
fi

readonly VM_BINARY="$REPOSITORY_DIR/build/bin/vm"
readonly RUN_ID="${VM_INTEGRATION_RUN_ID:-$(date -u +%Y%m%dT%H%M%SZ)-$$}"
readonly RUN_ROOT="$INTEGRATION_DIR/.work/$RUN_ID"
install -d -m 0700 "$RUN_ROOT"

start_vm_daemon "$VM_BINARY" "$RUN_ROOT/vm-daemon.log"
trap stop_vm_daemon EXIT

run_base() {
  local base=$1
  local base_root="$RUN_ROOT/$base"
  local state_dir="$base_root/state"
  local stack_file="$INTEGRATION_DIR/bases/$base/vm.yaml"
  local local_tag
  local_tag=$(local_l1_tag "$base")
  install -d -m 0700 "$base_root" "$state_dir"
  ensure_vm_identity "$state_dir"
  export VM_INTEGRATION_SSH_AUTHORIZED_KEY
  VM_INTEGRATION_SSH_AUTHORIZED_KEY=$(tr -d '\n' <"$state_dir/ssh/identity.pub")

  if [[ "${VM_INTEGRATION_USE_LOCAL:-}" == 1 ]]; then
    local build_state="$INTEGRATION_DIR/.work/build/state"
    printf 'Importing locally built %s\n' "$local_tag"
    "$VM_BINARY" --state-dir "$build_state" image export \
      --output - "$local_tag" \
      | "$VM_BINARY" --state-dir "$state_dir" image import \
          --tag "$local_tag" -
  else
    local remote_reference
    remote_reference=$(remote_l1_reference "$base")
    printf 'Pulling %s\n' "$remote_reference"
    "$VM_BINARY" --state-dir "$state_dir" image pull \
      --tag "$local_tag" "$remote_reference"
  fi

  cleanup_l1() {
    local status=$?
    trap - RETURN
    if [[ "$status" != 0 && "${VM_INTEGRATION_KEEP_FAILED:-}" == 1 ]]; then
      printf 'Retaining failed L1 %s in %s\n' "$base" "$state_dir" >&2
      return "$status"
    fi
    "$VM_BINARY" --state-dir "$state_dir" stack down \
      --force --remove-orphans -f "$stack_file" || true
    return "$status"
  }
  trap cleanup_l1 RETURN

  printf 'Starting %s L1\n' "$base"
  "$VM_BINARY" --state-dir "$state_dir" stack up -f "$stack_file"

  "$VM_BINARY" --state-dir "$state_dir" shell l1 -- \
    sh -ceu '. /etc/os-release; test "$VERSION_ID" = "$1"' -- "$(base_version "$base")"
  tar -C "$REPOSITORY_DIR" -cf - build/bin/vm integration/tests \
    | "$VM_BINARY" --state-dir "$state_dir" shell l1 -- \
        tar -C /home/vm -xf -

  "$VM_BINARY" --state-dir "$state_dir" shell l1 -- \
    sudo /home/vm/build/bin/vm host setup --apply --skip-deps --user-id 1000
  "$VM_BINARY" --state-dir "$state_dir" shell l1 -- /usr/local/bin/vm setup
  "$VM_BINARY" --state-dir "$state_dir" shell l1 -- /usr/local/bin/vm doctor
  "$VM_BINARY" --state-dir "$state_dir" shell l1 -- \
    sh -ceu 'test -c /dev/kvm; test -r /dev/kvm; test -w /dev/kvm; test -c /dev/vhost-vsock; grep -Eq "(vmx|svm)" /proc/cpuinfo'

  local test
  local -a tests
  mapfile -t tests < <(integration_tests)
  for test in "${tests[@]}"; do
    if test_runs_in_launcher "$test"; then
      continue
    fi
    local remote_test_dir="/home/vm/integration/tests/$test"
    local remote_state_dir="/home/vm/integration/.state/$RUN_ID/$test"
    printf 'Running %s in %s\n' "$test" "$base"
    local test_status=0
    "$VM_BINARY" --state-dir "$state_dir" shell l1 -- \
      env VM_INTEGRATION_STATE_DIR="$remote_state_dir" \
      VM_INTEGRATION_PACKER_LOG="${VM_INTEGRATION_PACKER_LOG:-}" \
      "$remote_test_dir/setup.sh" || test_status=$?
    if [[ "$test_status" == 0 ]]; then
      "$VM_BINARY" --state-dir "$state_dir" shell l1 -- \
        env VM_INTEGRATION_STATE_DIR="$remote_state_dir" \
        "$remote_test_dir/validate.sh" || test_status=$?
    fi
    "$VM_BINARY" --state-dir "$state_dir" shell l1 -- \
      env VM_INTEGRATION_STATE_DIR="$remote_state_dir" \
      "$remote_test_dir/destroy.sh" || {
        if [[ "$test_status" == 0 ]]; then
          test_status=1
        fi
      }
    if [[ "$test_status" != 0 ]]; then
      return "$test_status"
    fi
  done
}

has_nested_test() {
  local test
  local -a tests
  mapfile -t tests < <(integration_tests)
  for test in "${tests[@]}"; do
    if ! test_runs_in_launcher "$test"; then
      return 0
    fi
  done
  return 1
}

run_l1_topology_test() {
  local base=$1 test=$2
  local test_root="$RUN_ROOT/$base/$test-l1"
  local state_dir="$test_root/state"
  local test_dir="$INTEGRATION_DIR/tests/$test"
  local topology_tag="integration/l1-topology-host"
  install -d -m 0700 "$test_root" "$state_dir"
  ensure_vm_identity "$state_dir"
  export VM_INTEGRATION_SSH_AUTHORIZED_KEY
  VM_INTEGRATION_SSH_AUTHORIZED_KEY=$(tr -d '\n' <"$state_dir/ssh/identity.pub")

  if [[ "${VM_INTEGRATION_USE_LOCAL:-}" == 1 ]]; then
    local build_state="$INTEGRATION_DIR/.work/build/state"
    local local_tag
    local_tag=$(local_l1_tag "$base")
    printf 'Importing locally built %s as %s\n' "$local_tag" "$topology_tag"
    "$VM_BINARY" --state-dir "$build_state" image export \
      --output - "$local_tag" \
      | "$VM_BINARY" --state-dir "$state_dir" image import \
          --tag "$topology_tag" -
  else
    local remote_reference
    remote_reference=$(remote_l1_reference "$base")
    printf 'Pulling %s as %s\n' "$remote_reference" "$topology_tag"
    "$VM_BINARY" --state-dir "$state_dir" image pull \
      --tag "$topology_tag" "$remote_reference"
  fi

  printf 'Running L1 topology %s in %s\n' "$test" "$base"
  local test_status=0
  env VM_INTEGRATION_STATE_DIR="$state_dir" \
    VM_INTEGRATION_VM_BINARY="$VM_BINARY" \
    VM_INTEGRATION_REGISTRY_BINARY="$REPOSITORY_DIR/build/bin/vm-integration-registry" \
    VM_INTEGRATION_PACKER_LOG="${VM_INTEGRATION_PACKER_LOG:-}" \
    "$test_dir/setup.sh" || test_status=$?
  if [[ "$test_status" == 0 ]]; then
    env VM_INTEGRATION_STATE_DIR="$state_dir" \
      VM_INTEGRATION_VM_BINARY="$VM_BINARY" \
      "$test_dir/validate.sh" || test_status=$?
  fi
  if [[ "$test_status" != 0 && "${VM_INTEGRATION_KEEP_FAILED:-}" == 1 ]]; then
    printf 'Retaining failed L1 topology %s in %s\n' "$test" "$state_dir" >&2
    return "$test_status"
  fi
  env VM_INTEGRATION_STATE_DIR="$state_dir" \
    VM_INTEGRATION_VM_BINARY="$VM_BINARY" \
    "$test_dir/destroy.sh" || {
      if [[ "$test_status" == 0 ]]; then
        test_status=1
      fi
    }
  return "$test_status"
}

mapfile -t bases < <(integration_bases)
for base in "${bases[@]}"; do
  if has_nested_test; then
    run_base "$base"
  fi
  mapfile -t tests < <(integration_tests)
  for test in "${tests[@]}"; do
    if test_runs_in_launcher "$test"; then
      run_l1_topology_test "$base" "$test"
    fi
  done
done

printf 'Nested integration matrix %s passed.\n' "$RUN_ID"
