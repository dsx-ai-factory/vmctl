#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_INTEGRATION_STATE_DIR:?VM_INTEGRATION_STATE_DIR is required}"
: "${VM_INTEGRATION_VM_BINARY:?VM_INTEGRATION_VM_BINARY is required}"
readonly TEST_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly VM_BINARY="$VM_INTEGRATION_VM_BINARY"
readonly REGISTRY_HOST="127.0.0.1:5000"
readonly REGISTRY_REFERENCE="$REGISTRY_HOST/vm/integration-workload:acceptance"
readonly BUILDER_STATE="/home/vm/integration/.state/registry-transfer-builder"
readonly RUNNER_STATE="/home/vm/integration/.state/registry-transfer-runner"
readonly IMAGE_TAG="integration/registry-transfer/workload"

outer_vm() {
  "$VM_BINARY" --state-dir "$VM_INTEGRATION_STATE_DIR" "$@"
}

expected_hash=$(<"$VM_INTEGRATION_STATE_DIR/expected-image-hash")
expected_manifest=$(<"$VM_INTEGRATION_STATE_DIR/expected-manifest-digest")

anonymous_status=$(outer_vm shell runner -- curl -sS \
  --output /dev/null --write-out '%{http_code}' \
  "http://$REGISTRY_HOST/v2/")
if [[ "$anonymous_status" != 401 ]]; then
  printf 'anonymous registry request returned %s, expected 401\n' \
    "$anonymous_status" >&2
  exit 1
fi
outer_vm shell runner -- test ! -e /home/vm/.config/vm/registry-auth.json

builder_key=$(outer_vm shell builder -- cat "$BUILDER_STATE/ssh/identity.pub")
runner_key=$(outer_vm shell runner -- cat "$RUNNER_STATE/ssh/identity.pub")
if [[ "$builder_key" == "$runner_key" ]]; then
  printf 'builder and runner unexpectedly share a managed SSH identity\n' >&2
  exit 1
fi

pulled_hash=$(outer_vm shell runner -- /usr/local/bin/vm \
  --state-dir "$RUNNER_STATE" image pull \
  --tag "$IMAGE_TAG" "$REGISTRY_REFERENCE")
if [[ "$pulled_hash" != "$expected_hash" ]]; then
  printf 'runner pulled %s, expected builder image %s\n' \
    "$pulled_hash" "$expected_hash" >&2
  exit 1
fi

outer_vm shell runner -- /usr/local/bin/vm \
  --state-dir "$RUNNER_STATE" stack validate \
  -f /home/vm/integration/tests/registry-transfer/runner.yaml
outer_vm shell runner -- env VM_INTEGRATION_SSH_AUTHORIZED_KEY="$runner_key" \
  /usr/local/bin/vm \
  --state-dir "$RUNNER_STATE" stack up \
  -f /home/vm/integration/tests/registry-transfer/runner.yaml
sentinel=$(outer_vm shell runner -- /usr/local/bin/vm \
  --state-dir "$RUNNER_STATE" shell workload -- \
  cat /etc/vm-registry-transfer)
if [[ "$sentinel" != built-on-registry-builder ]]; then
  printf 'registry workload sentinel is invalid: %s\n' "$sentinel" >&2
  exit 1
fi

mapfile -t machine_ids < <(
  for machine in registry builder runner; do
    outer_vm shell "$machine" -- cat /etc/machine-id
  done
)
if [[ "${#machine_ids[@]}" != 3 ]] \
    || [[ "${machine_ids[0]}" == "${machine_ids[1]}" ]] \
    || [[ "${machine_ids[0]}" == "${machine_ids[2]}" ]] \
    || [[ "${machine_ids[1]}" == "${machine_ids[2]}" ]]; then
  printf 'registry, builder, and runner are not three distinct L1 hosts\n' >&2
  exit 1
fi

printf 'registry-transfer: runner pulled %s from %s and booted the builder sentinel.\n' \
  "$expected_hash" "$expected_manifest"
