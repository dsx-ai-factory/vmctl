#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_INTEGRATION_STATE_DIR:?VM_INTEGRATION_STATE_DIR is required}"
: "${VM_INTEGRATION_VM_BINARY:?VM_INTEGRATION_VM_BINARY is required}"
readonly TEST_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly VM_BINARY="$VM_INTEGRATION_VM_BINARY"
readonly RUNNER_STATE="/home/vm/integration/.state/registry-transfer-runner"

outer_vm() {
  "$VM_BINARY" --state-dir "$VM_INTEGRATION_STATE_DIR" "$@"
}

status=0
outer_vm shell runner -- /usr/local/bin/vm \
  --state-dir "$RUNNER_STATE" stack down --force --remove-orphans \
  -f /home/vm/integration/tests/registry-transfer/runner.yaml \
  || status=$?
outer_vm stack down --force --remove-orphans -f "$TEST_DIR/vm.yaml" \
  || status=$?
exit "$status"
