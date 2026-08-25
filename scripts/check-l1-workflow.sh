#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly REPOSITORY_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
readonly WORKFLOW="$REPOSITORY_DIR/.github/workflows/l1-acceptance.yml"
readonly RUNNER="$REPOSITORY_DIR/integration/scripts/run.sh"
readonly LIBRARY="$REPOSITORY_DIR/integration/scripts/lib.sh"
readonly ROOTS_DIR="$REPOSITORY_DIR/integration/roots"
readonly BASES_DIR="$REPOSITORY_DIR/integration/bases"

require_line() {
  local expected=$1
  if ! grep -Fx -- "$expected" "$WORKFLOW" >/dev/null; then
    printf 'L1 workflow is missing the required line: %s\n' "$expected" >&2
    return 1
  fi
}

require_text() {
  local expected=$1
  if ! grep -F -- "$expected" "$WORKFLOW" >/dev/null; then
    printf 'L1 workflow is missing the required capability check: %s\n' "$expected" >&2
    return 1
  fi
}

require_line '      group: nv-cpu-general'
require_line '      labels: linux-amd64-cpu16'
for capability in \
    'l1-image-build:' \
    'needs: l1-image-build' \
    'NVCR_USERNAME: $oauthtoken' \
    'NGC_CLI_API_KEY: ${{ secrets.NGC_CLI_API_KEY }}' \
    'VM_INTEGRATION_PUSH_REPLACE: "1"' \
    'just --justfile integration/Justfile build-push' \
    'if [[ -c /dev/kvm ]]' \
    VM_INTEGRATION_ACCELERATION \
    /dev/vhost-vsock \
    /dev/net/tun \
    MemAvailable \
    'df -PB1'; do
  require_text "$capability"
done
if grep -F -- 'vm-l1' "$WORKFLOW" >/dev/null; then
  printf 'L1 workflow still targets the retired vm-l1 runner label.\n' >&2
  exit 1
fi
for expected in 'readonly ACCELERATION="${VM_INTEGRATION_ACCELERATION:-nested-kvm}"' '--acceleration "$ACCELERATION"'; do
  if ! grep -F -- "$expected" "$RUNNER" >/dev/null; then
    printf 'L1 harness is missing the required acceleration behavior: %s\n' "$expected" >&2
    exit 1
  fi
done
if ! grep -F -- '--env VM_INTEGRATION_ACCELERATION="${VM_INTEGRATION_ACCELERATION:-}"' "$LIBRARY" >/dev/null; then
  printf 'L1 launcher does not forward VM_INTEGRATION_ACCELERATION.\n' >&2
  exit 1
fi

for template in "$ROOTS_DIR"/*/Image.pkr.hcl "$BASES_DIR"/*/Image.pkr.hcl; do
  if grep -Eq '^[[:space:]]*accelerator[[:space:]]*=' "$template"; then
    printf 'L1 image template forces an accelerator instead of allowing KVM/TCG fallback: %s\n' \
      "$template" >&2
    exit 1
  fi
  if grep -Eq '^[[:space:]]*cpu_model[[:space:]]*=[[:space:]]*"host"' "$template"; then
    printf 'L1 image template forces the KVM-only host CPU model: %s\n' "$template" >&2
    exit 1
  fi
done

for template in \
    "$ROOTS_DIR/rocky-10.2/Image.pkr.hcl" \
    "$BASES_DIR/rocky-10.2/Image.pkr.hcl"; do
  if ! grep -Eq '^[[:space:]]*cpu_model[[:space:]]*=[[:space:]]*"max"' "$template"; then
    printf 'Rocky Linux 10 L1 image template does not expose the x86-64-v3 CPU baseline under TCG: %s\n' \
      "$template" >&2
    exit 1
  fi
done

printf 'L1 workflow runner routing, acceleration fallback, and capability checks are correct.\n'
