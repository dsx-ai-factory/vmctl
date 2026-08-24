#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

if [[ "${VM_INTEGRATION_CONTAINER:-}" != 1 ]]; then
  require_command docker
  run_in_launcher "$REPOSITORY_DIR/integration/scripts/check.sh"
fi

require_file "$REPOSITORY_DIR/build/bin/vm"
validate_selection

if [[ "$(id -u)" == 0 ]]; then
  printf 'Launcher process unexpectedly runs as root.\n' >&2
  exit 1
fi

while IFS= read -r script; do
  bash -n "$script"
done < <(find "$INTEGRATION_DIR" -type f -name '*.sh' -print | sort)

retention_line=$(grep -nF 'Retaining failed %s topology and L1 %s' \
  "$INTEGRATION_DIR/scripts/run.sh" | cut -d: -f1 || true)
nested_destroy_line=$(grep -nF '"$remote_test_dir/destroy.sh"' \
  "$INTEGRATION_DIR/scripts/run.sh" | head -n 1 | cut -d: -f1 || true)
if [[ -z "$retention_line" || -z "$nested_destroy_line" \
    || "$retention_line" -ge "$nested_destroy_line" ]]; then
  printf 'Nested failure retention must precede destructive test cleanup.\n' >&2
  exit 1
fi

validation_state="$INTEGRATION_DIR/.work/check/state"
validation_root="$INTEGRATION_DIR/.work/check"
install -d -m 0700 "$validation_root" "$validation_state"
start_vm_daemon "$REPOSITORY_DIR/build/bin/vm" "$validation_root/vm-daemon.log"
trap stop_vm_daemon EXIT
mapfile -t bases < <(integration_bases)
mapfile -t tests < <(integration_test_definitions)
for test in "${tests[@]}"; do
  validate_test_definition "$test"
done
for base in "${bases[@]}"; do
  root_template="$INTEGRATION_DIR/roots/$base/Image.pkr.hcl"
  if ! grep -Eq 'cloud-init status --wait' "$root_template"; then
    printf 'Root Packer template does not wait for cloud-init: %s\n' \
      "$root_template" >&2
    exit 1
  fi
  child_template="$INTEGRATION_DIR/bases/$base/Image.pkr.hcl"
  for contract in \
      'iso_url[[:space:]]*=[[:space:]]*var.vm_parent_url' \
      'iso_checksum[[:space:]]*=[[:space:]]*var.vm_parent_checksum' \
      'use_backing_file[[:space:]]*=[[:space:]]*true' \
      'skip_compaction[[:space:]]*=[[:space:]]*true'; do
    if ! grep -Eq "$contract" "$child_template"; then
      printf 'Layered Packer contract is missing from %s: %s\n' \
        "$child_template" "$contract" >&2
      exit 1
    fi
  done
  "$REPOSITORY_DIR/build/bin/vm" --state-dir "$validation_state" \
    stack validate -f "$INTEGRATION_DIR/bases/$base/vm.yaml"
done
for test in "${tests[@]}"; do
  while IFS= read -r stack_file; do
    "$REPOSITORY_DIR/build/bin/vm" --state-dir "$validation_state" \
      stack validate -f "$stack_file"
  done < <(find "$INTEGRATION_DIR/tests/$test" -maxdepth 1 \
    -type f -name '*.yaml' -print | sort)
done

printf 'Integration harness validation passed as uid %s.\n' "$(id -u)"
