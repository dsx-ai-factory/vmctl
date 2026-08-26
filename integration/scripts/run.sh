#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

if [[ "${VM_INTEGRATION_CONTAINER:-}" != 1 ]]; then
  require_command docker
  validate_selection
  export VM_INTEGRATION_RUN_ID="${VM_INTEGRATION_RUN_ID:-$(date -u +%Y%m%dT%H%M%SZ)-$$}"
  validate_run_id "$VM_INTEGRATION_RUN_ID"
  if [[ -z "${VM_INTEGRATION_ACCELERATION:-}" ]]; then
    if [[ -c /dev/kvm ]]; then
      export VM_INTEGRATION_ACCELERATION=nested-kvm
    else
      export VM_INTEGRATION_ACCELERATION=tcg
    fi
  fi
  if integration_test_selected release-install; then
    "$INTEGRATION_DIR/scripts/prepare-release.sh" "$VM_INTEGRATION_RUN_ID"
  fi
  run_in_launcher "$REPOSITORY_DIR/integration/scripts/run.sh"
fi

require_file "$REPOSITORY_DIR/build/bin/vm"
require_file "$REPOSITORY_DIR/build/bin/vm-integration-result"
validate_selection
if [[ "${VM_INTEGRATION_USE_LOCAL:-}" != 1 ]]; then
  : "${NVCR_REPOSITORY:?NVCR_REPOSITORY must name the NVCR repository}"
  : "${VM_INTEGRATION_TAG:?VM_INTEGRATION_TAG must be an immutable image tag}"
fi

readonly VM_BINARY="$REPOSITORY_DIR/build/bin/vm"
readonly RESULT_BINARY="$REPOSITORY_DIR/build/bin/vm-integration-result"
readonly RUN_ID="${VM_INTEGRATION_RUN_ID:-$(date -u +%Y%m%dT%H%M%SZ)-$$}"
validate_run_id "$RUN_ID"
readonly RUN_ROOT="$INTEGRATION_DIR/.work/$RUN_ID"
readonly RESULTS_DIR="$RUN_ROOT/results"
readonly VM_VERSION_FILE="$RUN_ROOT/vm-version.json"
readonly SOURCE_REVISION="${VM_INTEGRATION_SOURCE_REVISION:-unknown}"
readonly ACCELERATION="${VM_INTEGRATION_ACCELERATION:-nested-kvm}"
readonly RUN_STARTED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
case "$ACCELERATION" in
  nested-kvm | tcg) ;;
  *)
    printf 'Invalid integration acceleration: %s\n' "$ACCELERATION" >&2
    exit 2
    ;;
esac
install -d -m 0700 "$RUN_ROOT" "$RESULTS_DIR"
"$VM_BINARY" version --format json >"$VM_VERSION_FILE"

finalize_run() {
  local status=$?
  local result=passed
  trap - EXIT
  stop_vm_daemon
  if [[ "$status" != 0 ]]; then
    result=failed
  fi
  if "$RESULT_BINARY" summary \
      --output "$RESULTS_DIR/manifest.json" \
      --results-directory "$RESULTS_DIR" \
      --run-id "$RUN_ID" \
      --source-revision "$SOURCE_REVISION" \
      --vm-version-file "$VM_VERSION_FILE" \
      --bases "${VM_INTEGRATION_BASES:-$DEFAULT_INTEGRATION_BASES}" \
      --tests "${VM_INTEGRATION_TESTS:-$DEFAULT_INTEGRATION_TESTS}" \
      --started-at "$RUN_STARTED_AT" \
      --finished-at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
      --result "$result"; then
    :
  else
    printf 'Failed to write integration run manifest.\n' >&2
    status=1
  fi
  exit "$status"
}
trap finalize_run EXIT
start_vm_daemon "$VM_BINARY" "$RUN_ROOT/vm-daemon.log"

record_result() {
  local base=$1 base_reference=$2 image_identity=$3 test=$4 topology=$5
  local started_at=$6 finished_at=$7 result=$8 failed_phase=$9 cleanup_result=${10}
  "$RESULT_BINARY" record \
    --output "$RESULTS_DIR/${base}--${test}.json" \
    --run-id "$RUN_ID" \
    --source-revision "$SOURCE_REVISION" \
    --vm-version-file "$VM_VERSION_FILE" \
    --base "$base" \
    --base-reference "$base_reference" \
    --image-identity "$image_identity" \
    --test "$test" \
    --topology "$topology" \
    --acceleration "$ACCELERATION" \
    --started-at "$started_at" \
    --finished-at "$finished_at" \
    --result "$result" \
    --failed-phase "$failed_phase" \
    --cleanup-result "$cleanup_result"
}

ensure_remote_test_identity() {
  local outer_state=$1 remote_state=$2
  "$VM_BINARY" --state-dir "$outer_state" shell l1 -- \
    sh -ceu '
      identity_dir=$1/ssh
      if [ -f "$identity_dir/identity" ] && [ -f "$identity_dir/identity.pub" ]; then
        exit 0
      fi
      if [ -e "$identity_dir/identity" ] || [ -e "$identity_dir/identity.pub" ]; then
        printf "Managed SSH identity is incomplete in %s\n" "$identity_dir" >&2
        exit 1
      fi
      install -d -m 0700 "$identity_dir"
      ssh-keygen -q -t ed25519 -N "" -C vm-managed -f "$identity_dir/identity"
      chmod 0600 "$identity_dir/identity"
      chmod 0644 "$identity_dir/identity.pub"
    ' -- "$remote_state"
}

prepare_library_images() {
  local outer_state=$1 remote_state=$2 source_state=$outer_state image reference
  ensure_remote_test_identity "$outer_state" "$remote_state" || return
  PREPARED_TEST_SSH_KEY=$("$VM_BINARY" --state-dir "$outer_state" shell l1 -- \
    cat "$remote_state/ssh/identity.pub") || return
  PREPARED_TEST_SSH_KEY=${PREPARED_TEST_SSH_KEY//$'\n'/}
  case "$PREPARED_TEST_SSH_KEY" in
    ssh-ed25519\ *) ;;
    *)
      printf 'Nested reusable-library state did not produce an Ed25519 SSH public key.\n' >&2
      return 1
      ;;
  esac

  if [[ "${VM_INTEGRATION_USE_LOCAL:-}" == 1 ]]; then
    source_state=${VM_INTEGRATION_LIBRARY_STATE_DIR:-$REPOSITORY_DIR/.state}
  fi
  for image in $LIBRARY_IMAGE_TAGS; do
    if [[ "${VM_INTEGRATION_USE_LOCAL:-}" != 1 ]]; then
      reference=$(remote_library_reference "$image") || return
      printf 'Pulling reusable image %s\n' "$reference"
      "$VM_BINARY" --state-dir "$source_state" image pull \
        --tag "$image" "$reference" >&2 || return
    fi
    printf 'Importing reusable image %s into L1 test state\n' "$image"
    "$VM_BINARY" --state-dir "$source_state" image export "$image" --output - \
      | "$VM_BINARY" --state-dir "$outer_state" shell l1 -- \
          /usr/local/bin/vm --state-dir "$remote_state" image import \
            --tag "$image" --replace - >&2 || return
  done
}

run_base() {
  local base=$1
  local base_root="$RUN_ROOT/$base"
  local state_dir="$base_root/state"
  local stack_file="$INTEGRATION_DIR/bases/$base/vm.yaml"
  local local_tag base_reference base_identity
  local base_started_at
  base_started_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  local_tag=$(local_l1_tag "$base")
  install -d -m 0700 "$base_root" "$state_dir"
  ensure_vm_identity "$state_dir"
  export VM_INTEGRATION_SSH_AUTHORIZED_KEY
  VM_INTEGRATION_SSH_AUTHORIZED_KEY=$(tr -d '\n' <"$state_dir/ssh/identity.pub")

  if [[ "${VM_INTEGRATION_USE_LOCAL:-}" == 1 ]]; then
    local build_state="$INTEGRATION_DIR/.work/build/state"
    base_reference="local:$local_tag"
    printf 'Importing locally built %s\n' "$local_tag"
    if base_identity=$("$VM_BINARY" --state-dir "$build_state" image export \
        --output - "$local_tag" \
        | "$VM_BINARY" --state-dir "$state_dir" image import \
            --tag "$local_tag" -); then
      :
    else
      local status=$?
      record_result "$base" "$base_reference" unavailable _base nested-l2 \
        "$base_started_at" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" failed base-image not-run
      return "$status"
    fi
  else
    base_reference=$(remote_l1_reference "$base")
    printf 'Pulling %s\n' "$base_reference"
    if base_identity=$("$VM_BINARY" --state-dir "$state_dir" image pull \
        --tag "$local_tag" "$base_reference"); then
      :
    else
      local status=$?
      record_result "$base" "$base_reference" unavailable _base nested-l2 \
        "$base_started_at" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" failed base-image not-run
      return "$status"
    fi
  fi
  base_identity=${base_identity//$'\n'/}

  cleanup_l1() {
    local status=$?
    trap - RETURN
    if [[ "$status" != 0 && "${VM_INTEGRATION_KEEP_FAILED:-}" == 1 ]]; then
      printf 'Retaining failed L1 %s in %s\n' "$base" "$state_dir" >&2
      return "$status"
    fi
    local cleanup_status=0
    "$VM_BINARY" --state-dir "$state_dir" stack down \
      --force --remove-orphans -f "$stack_file" || cleanup_status=$?
    local record_status=0
    if [[ "$cleanup_status" == 0 ]]; then
      record_result "$base" "$base_reference" "$base_identity" _l1 nested-l2 \
        "$base_started_at" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" passed "" passed || record_status=$?
    else
      record_result "$base" "$base_reference" "$base_identity" _l1 nested-l2 \
        "$base_started_at" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" failed l1-destroy failed || record_status=$?
    fi
    if [[ "$status" == 0 && "$cleanup_status" != 0 ]]; then
      return "$cleanup_status"
    fi
    if [[ "$status" == 0 && "$record_status" != 0 ]]; then
      return "$record_status"
    fi
    return "$status"
  }
  trap cleanup_l1 RETURN

  printf 'Starting %s L1\n' "$base"
  if "$VM_BINARY" --state-dir "$state_dir" stack up -f "$stack_file"; then
    :
  else
    local status=$?
    record_result "$base" "$base_reference" "$base_identity" _base nested-l2 \
      "$base_started_at" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" failed l1-start not-run
    return "$status"
  fi

  if "$VM_BINARY" --state-dir "$state_dir" shell l1 -- \
      sh -ceu '. /etc/os-release; test "$VERSION_ID" = "$1"' -- "$(base_version "$base")"; then
    :
  else
    local status=$?
    record_result "$base" "$base_reference" "$base_identity" _base nested-l2 \
      "$base_started_at" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" failed base-version not-run
    return "$status"
  fi
  if tar -C "$REPOSITORY_DIR" \
      --exclude='*/output' --exclude='*/output/*' \
      -cf - build/bin/vm integration/tests library \
      | "$VM_BINARY" --state-dir "$state_dir" shell l1 -- tar -C /home/vm -xf -; then
    :
  else
    local status=$?
    record_result "$base" "$base_reference" "$base_identity" _base nested-l2 \
      "$base_started_at" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" failed payload-copy not-run
    return "$status"
  fi

  local status=0
  if "$VM_BINARY" --state-dir "$state_dir" shell l1 -- \
      sudo /home/vm/build/bin/vm host setup --apply --skip-deps --user-id 1000; then
    :
  else
    status=$?
  fi
  if [[ "$status" == 0 ]]; then
    "$VM_BINARY" --state-dir "$state_dir" shell l1 -- /usr/local/bin/vm setup || status=$?
  fi
  if [[ "$status" == 0 ]]; then
    "$VM_BINARY" --state-dir "$state_dir" shell l1 -- /usr/local/bin/vm doctor || status=$?
  fi
  if [[ "$status" == 0 ]]; then
    "$VM_BINARY" --state-dir "$state_dir" shell l1 -- \
      sh -ceu 'test -c /dev/vhost-vsock' || status=$?
  fi
  if [[ "$status" != 0 ]]; then
    record_result "$base" "$base_reference" "$base_identity" _base nested-l2 \
      "$base_started_at" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" failed l1-host-setup not-run
    return "$status"
  fi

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
    local failed_phase="" cleanup_result=passed result=passed
    local test_ssh_authorized_key=$VM_INTEGRATION_SSH_AUTHORIZED_KEY
    local started_at
    started_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
    if [[ "$test" == library-images ]]; then
      PREPARED_TEST_SSH_KEY=""
      prepare_library_images "$state_dir" "$remote_state_dir" \
        || { test_status=$?; failed_phase=setup; }
      if [[ "$test_status" == 0 ]]; then
        test_ssh_authorized_key=$PREPARED_TEST_SSH_KEY
      fi
    fi
    if [[ "$test_status" == 0 ]]; then
      "$VM_BINARY" --state-dir "$state_dir" shell l1 -- \
        env VM_INTEGRATION_STATE_DIR="$remote_state_dir" \
        VM_INTEGRATION_SSH_AUTHORIZED_KEY="$test_ssh_authorized_key" \
        VM_INTEGRATION_PACKER_LOG="${VM_INTEGRATION_PACKER_LOG:-}" \
        "$remote_test_dir/setup.sh" || { test_status=$?; failed_phase=setup; }
    fi
    if [[ "$test_status" == 0 ]]; then
      "$VM_BINARY" --state-dir "$state_dir" shell l1 -- \
        env VM_INTEGRATION_STATE_DIR="$remote_state_dir" \
        "$remote_test_dir/validate.sh" || { test_status=$?; failed_phase=validate; }
    fi
    if [[ "$test_status" != 0 && "${VM_INTEGRATION_KEEP_FAILED:-}" == 1 ]]; then
      printf 'Retaining failed %s topology and L1 %s in %s\n' \
        "$test" "$base" "$state_dir" >&2
      record_result "$base" "$base_reference" "$base_identity" "$test" nested-l2 \
        "$started_at" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" failed "$failed_phase" retained
      return "$test_status"
    fi
    "$VM_BINARY" --state-dir "$state_dir" shell l1 -- \
      env VM_INTEGRATION_STATE_DIR="$remote_state_dir" \
      "$remote_test_dir/destroy.sh" || {
        cleanup_result=failed
        if [[ "$test_status" == 0 ]]; then
          test_status=1
          failed_phase=destroy
        fi
      }
    if [[ "$test_status" != 0 ]]; then
      result=failed
    fi
    record_result "$base" "$base_reference" "$base_identity" "$test" nested-l2 \
      "$started_at" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$result" "$failed_phase" "$cleanup_result"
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
  local base_reference base_identity
  local started_at
  started_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  install -d -m 0700 "$test_root" "$state_dir"
  ensure_vm_identity "$state_dir"
  export VM_INTEGRATION_SSH_AUTHORIZED_KEY
  VM_INTEGRATION_SSH_AUTHORIZED_KEY=$(tr -d '\n' <"$state_dir/ssh/identity.pub")

  if [[ "${VM_INTEGRATION_USE_LOCAL:-}" == 1 ]]; then
    local build_state="$INTEGRATION_DIR/.work/build/state"
    local local_tag
    local_tag=$(local_l1_tag "$base")
    base_reference="local:$local_tag"
    printf 'Importing locally built %s as %s\n' "$local_tag" "$topology_tag"
    if base_identity=$("$VM_BINARY" --state-dir "$build_state" image export \
        --output - "$local_tag" \
        | "$VM_BINARY" --state-dir "$state_dir" image import \
            --tag "$topology_tag" -); then
      :
    else
      local status=$?
      record_result "$base" "$base_reference" unavailable "$test" launcher-topology \
        "$started_at" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" failed base-image not-run
      return "$status"
    fi
  else
    base_reference=$(remote_l1_reference "$base")
    printf 'Pulling %s as %s\n' "$base_reference" "$topology_tag"
    if base_identity=$("$VM_BINARY" --state-dir "$state_dir" image pull \
        --tag "$topology_tag" "$base_reference"); then
      :
    else
      local status=$?
      record_result "$base" "$base_reference" unavailable "$test" launcher-topology \
        "$started_at" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" failed base-image not-run
      return "$status"
    fi
  fi
  base_identity=${base_identity//$'\n'/}

  printf 'Running L1 topology %s in %s\n' "$test" "$base"
  local test_status=0
  local failed_phase="" cleanup_result=passed result=passed
  env VM_INTEGRATION_STATE_DIR="$state_dir" \
    VM_INTEGRATION_VM_BINARY="$VM_BINARY" \
    VM_INTEGRATION_REGISTRY_BINARY="$REPOSITORY_DIR/build/bin/vm-integration-registry" \
    VM_INTEGRATION_RELEASE_DIR="$RUN_ROOT/release" \
    VM_INTEGRATION_SOURCE_REVISION="$SOURCE_REVISION" \
    VM_INTEGRATION_PACKER_LOG="${VM_INTEGRATION_PACKER_LOG:-}" \
    "$test_dir/setup.sh" || { test_status=$?; failed_phase=setup; }
  if [[ "$test_status" == 0 ]]; then
    env VM_INTEGRATION_STATE_DIR="$state_dir" \
      VM_INTEGRATION_VM_BINARY="$VM_BINARY" \
      VM_INTEGRATION_RELEASE_DIR="$RUN_ROOT/release" \
      VM_INTEGRATION_SOURCE_REVISION="$SOURCE_REVISION" \
      "$test_dir/validate.sh" || { test_status=$?; failed_phase=validate; }
  fi
  if [[ "$test_status" != 0 && "${VM_INTEGRATION_KEEP_FAILED:-}" == 1 ]]; then
    printf 'Retaining failed L1 topology %s in %s\n' "$test" "$state_dir" >&2
    record_result "$base" "$base_reference" "$base_identity" "$test" launcher-topology \
      "$started_at" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" failed "$failed_phase" retained
    return "$test_status"
  fi
  env VM_INTEGRATION_STATE_DIR="$state_dir" \
    VM_INTEGRATION_VM_BINARY="$VM_BINARY" \
    VM_INTEGRATION_RELEASE_DIR="$RUN_ROOT/release" \
    VM_INTEGRATION_SOURCE_REVISION="$SOURCE_REVISION" \
    "$test_dir/destroy.sh" || {
      cleanup_result=failed
      if [[ "$test_status" == 0 ]]; then
        test_status=1
        failed_phase=destroy
      fi
    }
  if [[ "$test_status" != 0 ]]; then
    result=failed
  fi
  record_result "$base" "$base_reference" "$base_identity" "$test" launcher-topology \
    "$started_at" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$result" "$failed_phase" "$cleanup_result"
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
