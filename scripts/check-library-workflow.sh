#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly REPOSITORY_DIR="$(cd -- "$SCRIPT_DIR/.." && pwd)"
readonly PREP_ACTION="$REPOSITORY_DIR/.github/actions/prep-environment/action.yml"
readonly LIBRARY_WORKFLOW="$REPOSITORY_DIR/.github/workflows/library-acceptance.yml"
readonly L1_WORKFLOW="$REPOSITORY_DIR/.github/workflows/l1-acceptance.yml"

check_action_contract() {
  local expected
  local -a expectations=(
    'default: "false"'
    'run: just build'
    'run: sudo build/bin/vm host deps --install'
    'sudo build/bin/vm host setup \'
    '--apply \'
    '--development \'
    '--skip-deps \'
    '--user-id "$(id -u)"'
    'device=/dev/vhost-vsock'
    'run: build/bin/vm doctor'
  )

  if [[ ! -f "$PREP_ACTION" ]]; then
    printf 'VM environment preparation action is missing\n' >&2
    printf '  expected path: %s\n' "$PREP_ACTION" >&2
    printf '  hint: restore the shared preparation action used by VM acceptance workflows\n' >&2
    return 1
  fi

  for expected in "${expectations[@]}"; do
    if grep -Fq -- "$expected" "$PREP_ACTION"; then
      continue
    fi

    printf 'VM environment preparation action is incomplete\n' >&2
    printf '  action: %s\n' "$PREP_ACTION" >&2
    printf '  missing requirement: %s\n' "$expected" >&2
    printf '  hint: keep dependency installation, host setup, device checks, and doctor verification centralized in the action\n' >&2
    return 1
  done
}

check_job() {
  local workflow=$1
  local job=$2
  local terminal=$3
  local require_dependencies=$4
  local required_condition=${5:-}

  if awk \
    -v header="  $job:" \
    -v terminal="$terminal" \
    -v require_dependencies="$require_dependencies" \
    -v required_condition="$required_condition" '
    $0 == header {
      in_job = 1
      found_job = 1
      next
    }
    in_job && $0 ~ /^  [[:alnum:]_-]+:$/ {
      in_job = 0
    }
    in_job && $0 == "        uses: ./.github/actions/prep-environment" && action_line == 0 {
      action_line = NR
    }
    in_job && $0 == "          install-host-dependencies: \"true\"" && dependencies_line == 0 {
      dependencies_line = NR
    }
    in_job && required_condition != "" && index($0, required_condition) && condition_line == 0 {
      condition_line = NR
    }
    in_job && index($0, terminal) && terminal_line == 0 {
      terminal_line = NR
    }
    END {
      if (!found_job || action_line == 0 || terminal_line <= action_line) {
        exit 1
      }
      if (require_dependencies == "true" &&
          (dependencies_line <= action_line || dependencies_line >= terminal_line)) {
        exit 1
      }
      if (required_condition != "" &&
          (condition_line == 0 || condition_line >= action_line)) {
        exit 1
      }
    }
  ' "$workflow"; then
    return
  fi

  printf 'VM acceptance environment preparation is incomplete\n' >&2
  printf '  workflow: %s\n' "$workflow" >&2
  printf '  job: %s\n' "$job" >&2
  printf '  expected action: ./.github/actions/prep-environment\n' >&2
  printf '  expected later step: %s\n' "$terminal" >&2
  printf '  hint: prepare the VM host through the shared action before running VM work\n' >&2
  return 1
}

check_action_contract

for job in root-build image-build composition; do
  check_job "$LIBRARY_WORKFLOW" "$job" 'run: just test-library' true
done

check_job \
  "$L1_WORKFLOW" \
  l1-image-build \
  'run: just --justfile integration/Justfile build-push' \
  false \
  "if: steps.changes.outputs.rebuild == 'true'"
check_job "$L1_WORKFLOW" l1-acceptance 'run: just test-integration all' false

if rg -n 'run: just setup-dev' "$LIBRARY_WORKFLOW" "$L1_WORKFLOW"; then
  printf 'VM acceptance workflow bypasses shared environment preparation\n' >&2
  printf '  hint: replace direct setup-dev calls with ./.github/actions/prep-environment\n' >&2
  exit 1
fi

printf 'VM acceptance workflows prepare and verify host access through the shared action.\n'
