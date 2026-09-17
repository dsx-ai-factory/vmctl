#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

: "${VM_INTEGRATION_STATE_DIR:?VM_INTEGRATION_STATE_DIR is required}"
readonly TEST_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly VM_BINARY="${VM_INTEGRATION_VM_BINARY:-vm}"
readonly LOCAL_STATE="$VM_INTEGRATION_STATE_DIR/local"
readonly LEFT_STATE="$VM_INTEGRATION_STATE_DIR/left"
readonly RIGHT_STATE="$VM_INTEGRATION_STATE_DIR/right"
readonly DEVICE_NAME=integration-devices/doorbell
readonly IMAGE_TAG=library/ubuntu-26.04-amd64:latest

vm_for() {
  local state=$1
  shift
  "$VM_BINARY" --state-dir "$state" "$@"
}

copy_identity() {
  local state=$1
  install -d -m 0700 "$state/ssh"
  install -m 0600 "$VM_INTEGRATION_STATE_DIR/ssh/identity" "$state/ssh/identity"
  install -m 0644 "$VM_INTEGRATION_STATE_DIR/ssh/identity.pub" "$state/ssh/identity.pub"
}
