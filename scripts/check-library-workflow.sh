#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly REPOSITORY_DIR="$(cd -- "$SCRIPT_DIR/.." && pwd)"
readonly WORKFLOW="$REPOSITORY_DIR/.github/workflows/library-acceptance.yml"

check_job() {
  local job=$1
  if awk -v header="  $job:" '
    $0 == header {
      in_job = 1
      found_job = 1
      next
    }
    in_job && $0 ~ /^  [[:alnum:]_-]+:$/ {
      in_job = 0
    }
    in_job && $0 == "          just build" && build_line == 0 {
      build_line = NR
    }
    in_job && $0 == "          sudo build/bin/vm host deps --install" && install_line == 0 {
      install_line = NR
    }
    in_job && $0 ~ /^        run: just test-library( |$)/ && test_line == 0 {
      test_line = NR
    }
    END {
      if (!found_job || build_line == 0 || install_line <= build_line || test_line <= install_line) {
        exit 1
      }
    }
  ' "$WORKFLOW"; then
    return
  fi

  printf 'Library acceptance host dependency setup is incomplete\n' >&2
  printf '  job: %s\n' "$job" >&2
  printf '  expected sequence: just build -> sudo build/bin/vm host deps --install -> just test-library\n' >&2
  printf '  hint: install VM host dependencies before running the library acceptance test\n' >&2
  return 1
}

for job in root-build image-build composition; do
  check_job "$job"
done

printf 'Library acceptance workflow installs VM host dependencies before every VM test.\n'
