#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly REPOSITORY_DIR="$(cd -- "$SCRIPT_DIR/.." && pwd)"
readonly ACTION="$REPOSITORY_DIR/.github/actions/prep-environment/action.yml"
readonly L1="$REPOSITORY_DIR/.github/workflows/l1-acceptance.yml"

fail() {
  printf 'CI does not consistently use the installed VM executable\n' >&2
  printf '  failed condition: %s\n' "$1" >&2
  printf '  hint: install once before host setup and reuse that executable for acceptance\n' >&2
  return 1
}

# Check the cross-step environment contract without a YAML package dependency.
for expected in \
  'GOBIN: ${{ runner.temp }}/vm-tools/bin' \
  'just install-vm' \
  'printf '\''%s\n'\'' "$GOBIN" >> "$GITHUB_PATH"' \
  'printf '\''GOBIN=%s\n'\'' "$GOBIN" >> "$GITHUB_ENV"'; do
  if ! grep -Fq "$expected" "$ACTION"; then
    fail "shared preparation is missing: $expected"
  fi
done
if ! awk '
  /just install-vm/ { install_line = NR }
  /run: just ci-prepare-vm-host/ { setup_line = NR }
  END { exit !(install_line && setup_line > install_line) }
' "$ACTION"; then
  fail 'host setup must follow installation'
fi
if rg -n 'go (build|install).*([/]cmd/vm|[/]bin/vm"|[/]bin/vm )|just install-vm' "$L1"; then
  fail 'L1 rebuilds the executable after host preparation'
fi

if ! grep -Fq 'VM_BINARY=$(command -v vm)' "$REPOSITORY_DIR/integration/scripts/run-l0-acceptance.sh"; then
  fail 'functional acceptance must resolve the authorized executable from PATH'
fi
if ! grep -Fq 'PATH="${GOBIN:-{{ justfile_directory() }}/../build/bin}:$PATH"' "$REPOSITORY_DIR/integration/Justfile"; then
  fail 'functional acceptance must preserve the CI installation directory'
fi
if rg -n 'just install-vm|go (build|install).*[/]cmd/vm' "$REPOSITORY_DIR/.github/workflows/functional-acceptance.yml"; then
  fail 'functional acceptance reinstalls vm after host preparation'
fi

readonly TEST_ROOT=$(mktemp -d)
trap 'rm -rf -- "$TEST_ROOT"' EXIT
readonly TOOL_DIR="$TEST_ROOT/installed tools/bin"
install -d "$TOOL_DIR"
install -m 0755 "$SCRIPT_DIR/testdata/ci-vm-install/vm" "$TOOL_DIR/vm"
install -m 0755 "$SCRIPT_DIR/testdata/ci-vm-install/sudo" "$TOOL_DIR/sudo"
export VM_INSTALL_TEST_LOG="$TEST_ROOT/invocations"

# Run the real host-preparation recipe with harmless executable fixtures.
# In particular, sudo must receive the same absolute path used by doctor.
PATH="$TOOL_DIR:$PATH" just --justfile "$REPOSITORY_DIR/Justfile" ci-prepare-vm-host
printf '%s|%s\n' \
  "$TOOL_DIR/vm" 'host deps --install --build-tools' \
  "$TOOL_DIR/vm" "host setup --apply --development --skip-deps --user-id $(id -u)" \
  "$TOOL_DIR/vm" 'doctor' > "$TEST_ROOT/expected"
if ! cmp -s "$TEST_ROOT/expected" "$VM_INSTALL_TEST_LOG"; then
  diff -u "$TEST_ROOT/expected" "$VM_INSTALL_TEST_LOG" >&2 || fail 'host preparation selected a different executable or invocation'
fi
printf 'CI VM installation regression checks passed.\n'
