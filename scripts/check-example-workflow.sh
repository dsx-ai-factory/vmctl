#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly REPOSITORY_DIR="$(cd -- "$SCRIPT_DIR/.." && pwd)"
readonly EXAMPLE_WORKFLOW="$REPOSITORY_DIR/.github/workflows/example-tests.yml"
readonly REQUIRED_CI="$REPOSITORY_DIR/.github/workflows/ci.yml"

fail() {
  local summary=$1
  local context=$2
  local hint=$3

  printf '%s\n' "$summary" >&2
  printf '  %s\n' "$context" >&2
  printf '  hint: %s\n' "$hint" >&2
  return 1
}

if [[ ! -f "$EXAMPLE_WORKFLOW" ]]; then
  fail \
    'Post-merge example workflow is missing' \
    "expected path: $EXAMPLE_WORKFLOW" \
    'restore the main-only example workflow'
fi

for expected in \
  'uses: actions/setup-go@v7' \
  'go-version-file: go.mod' \
  'cache-dependency-path: go.sum'; do
  if grep -Fq -- "$expected" "$EXAMPLE_WORKFLOW"; then
    continue
  fi
  fail \
    'Post-merge example workflow does not install the repository Go toolchain' \
    "missing requirement: $expected" \
    'install the Go version from go.mod before building example dependencies'
done

if ! grep -Fq -- 'VM_BIN: ${{ github.workspace }}/build/bin/vm' "$EXAMPLE_WORKFLOW"; then
  fail \
    'Post-merge example workflow does not provide the current vm binary' \
    "workflow: $EXAMPLE_WORKFLOW" \
    'inject the repository-built vm path through VM_BIN when running example tests'
fi

if ! awk '
  $0 == "        run: just build" && build_line == 0 {
    build_line = NR
  }
  $0 == "        run: just test-examples \"$EXAMPLE_TEST\"" && test_line == 0 {
    test_line = NR
  }
  END {
    exit(build_line > 0 && test_line > build_line ? 0 : 1)
  }
' "$EXAMPLE_WORKFLOW"; then
  fail \
    'Post-merge example workflow can run without repository commands' \
    "workflow: $EXAMPLE_WORKFLOW" \
    'run just build before just test-examples'
fi

if ! grep -Fq -- './scripts/check-example-workflow.sh' "$REQUIRED_CI"; then
  fail \
    'Required CI does not validate the example workflow build contract' \
    "workflow: $REQUIRED_CI" \
    'run scripts/check-example-workflow.sh with the repository checks'
fi

printf 'Example tests build repository commands before execution.\n'
