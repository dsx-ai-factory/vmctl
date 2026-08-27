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
require_file "$INTEGRATION_DIR/scripts/run-l0-acceptance.sh"
require_file "$INTEGRATION_DIR/scripts/run-l1-compat.sh"
validate_base_selection
validate_acceptance_selection

if [[ "$(id -u)" == 0 ]]; then
  printf 'Launcher process unexpectedly runs as root.\n' >&2
  exit 1
fi

"$INTEGRATION_DIR/scripts/check-runtime-directory.sh"

while IFS= read -r script; do
  bash -n "$script"
done < <(find "$INTEGRATION_DIR" -type f -name '*.sh' -print | sort)

retention_line=$(grep -nF 'Retaining failed %s topology in %s' \
  "$INTEGRATION_DIR/scripts/run-l0-acceptance.sh" | cut -d: -f1 || true)
destroy_line=$(grep -nF '"$test_dir/destroy.sh"' \
  "$INTEGRATION_DIR/scripts/run-l0-acceptance.sh" | head -n 1 | cut -d: -f1 || true)
if [[ -z "$retention_line" || -z "$destroy_line" \
    || "$retention_line" -ge "$destroy_line" ]]; then
  printf 'L0 failure retention must precede destructive test cleanup.\n' >&2
  exit 1
fi

for contract in \
    'readonly ACCELERATION="$(host_acceleration)"' \
    '--acceleration "$ACCELERATION"'; do
  if grep -Fq -- "$contract" "$INTEGRATION_DIR/scripts/run-l0-acceptance.sh"; then
    continue
  fi
  printf 'L0 acceleration result contract is missing: %s\n' "$contract" >&2
  exit 1
done
if grep -Fq -- '--acceleration kvm' \
    "$INTEGRATION_DIR/scripts/run-l0-acceptance.sh"; then
  printf 'L0 acceptance result metadata must not hard-code KVM.\n' >&2
  exit 1
fi

for contract in \
    'host setup --apply --user-id 1000' \
    'if [[ "$base" == rocky-* ]]' \
    'for cycle in 1 2; do' \
    '/usr/local/bin/vm setup' \
    '/usr/local/bin/vm doctor' \
    'systemctl --user is-active --quiet vm-daemon.service' \
    'test -S "$socket_path"' \
    '/usr/local/bin/vm network list'; do
  if grep -Fq -- "$contract" "$INTEGRATION_DIR/scripts/run-l1-compat.sh"; then
    continue
  fi
  printf 'L1 compatibility contract is missing: %s\n' "$contract" >&2
  exit 1
done
if grep -Eq -- 'integration/tests|/usr/local/bin/vm image|stack up --build' \
    "$INTEGRATION_DIR/scripts/run-l1-compat.sh"; then
  printf 'L1 compatibility must not run functional acceptance or guest-image work.\n' >&2
  exit 1
fi

for base in debian-13 ubuntu-22.04 ubuntu-24.04 ubuntu-26.04; do
  provision="$INTEGRATION_DIR/bases/$base/provision.sh"
  if grep -Eqi -- 'packer|qemu|ipxe|wireguard|gcc-aarch64' "$provision"; then
    printf 'Automatic-setup compatibility base preinstalls vm dependencies: %s\n' \
      "$provision" >&2
    exit 1
  fi
done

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
