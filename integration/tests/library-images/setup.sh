#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_INTEGRATION_STATE_DIR:?VM_INTEGRATION_STATE_DIR is required}"
readonly TEST_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly REPOSITORY_DIR="$(cd -- "$TEST_DIR/../../.." && pwd)"
readonly VM_BINARY="${VM_INTEGRATION_VM_BINARY:-/usr/local/bin/vm}"

if [[ "${VM_INTEGRATION_PACKER_LOG:-}" == 1 ]]; then
  export PACKER_LOG=1
fi

vm() {
  "$VM_BINARY" --state-dir "$VM_INTEGRATION_STATE_DIR" "$@"
}

install -d -m 0700 "$VM_INTEGRATION_STATE_DIR"
vm stack validate -f "$TEST_DIR/vm.yaml"
readonly ARM64_SERIAL_LOG=/tmp/vm-library-arm64-serial.log
rm -f "$ARM64_SERIAL_LOG"
if ! vm image build -t library/ubuntu-26.04-arm64 \
    "$REPOSITORY_DIR/library/roots/ubuntu-26.04-arm64"; then
  if [[ -r "$ARM64_SERIAL_LOG" ]]; then
    printf 'arm64 builder serial console:\n' >&2
    tail -n 200 "$ARM64_SERIAL_LOG" >&2
  fi
  exit 1
fi
vm image build -t library/ubuntu-26.04-amd64 \
  "$REPOSITORY_DIR/library/roots/ubuntu-26.04-amd64"
vm stack up --build -f "$TEST_DIR/vm.yaml"
