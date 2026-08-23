#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_INTEGRATION_STATE_DIR:?VM_INTEGRATION_STATE_DIR is required}"
readonly TEST_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly VM_BINARY="${VM_INTEGRATION_VM_BINARY:-/usr/local/bin/vm}"

if [[ "${VM_INTEGRATION_PACKER_LOG:-}" == 1 ]]; then
  export PACKER_LOG=1
fi

install -d -m 0700 "$VM_INTEGRATION_STATE_DIR"
"$VM_BINARY" --state-dir "$VM_INTEGRATION_STATE_DIR" \
  stack validate -f "$TEST_DIR/vm.yaml"
"$VM_BINARY" --state-dir "$VM_INTEGRATION_STATE_DIR" image build \
  -t library/ubuntu-26.04-amd64 \
  "$TEST_DIR/../../../library/roots/ubuntu-26.04-amd64"
"$VM_BINARY" --state-dir "$VM_INTEGRATION_STATE_DIR" \
  stack up --build -f "$TEST_DIR/vm.yaml"
