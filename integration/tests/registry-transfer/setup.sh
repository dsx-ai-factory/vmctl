#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_INTEGRATION_STATE_DIR:?VM_INTEGRATION_STATE_DIR is required}"
: "${VM_INTEGRATION_VM_BINARY:?VM_INTEGRATION_VM_BINARY is required}"
: "${VM_INTEGRATION_REGISTRY_BINARY:?VM_INTEGRATION_REGISTRY_BINARY is required}"
readonly TEST_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly REPOSITORY_DIR="$(cd -- "$TEST_DIR/../../.." && pwd)"
readonly VM_BINARY="$VM_INTEGRATION_VM_BINARY"
readonly REGISTRY_BINARY="$VM_INTEGRATION_REGISTRY_BINARY"
readonly REGISTRY_ADDRESS="10.92.0.10"
readonly REGISTRY_HOST="127.0.0.1:5000"
readonly REGISTRY_REFERENCE="$REGISTRY_HOST/vm/integration-workload:acceptance"
readonly REGISTRY_USERNAME="vm-integration"
readonly REGISTRY_PASSWORD="registry-test-password"
readonly IMAGE_TAG="integration/registry-transfer/workload"
readonly BUILDER_STATE="/home/vm/integration/.state/registry-transfer-builder"
readonly RUNNER_STATE="/home/vm/integration/.state/registry-transfer-runner"

outer_vm() {
  "$VM_BINARY" --state-dir "$VM_INTEGRATION_STATE_DIR" "$@"
}

configure_address() {
  local machine=$1 mac=$2 address=$3
  outer_vm shell "$machine" -- sh -ceu '
    wanted=$(printf "%s" "$1" | tr "A-F" "a-f")
    interface=""
    for address_file in /sys/class/net/*/address; do
      [ "$(cat "$address_file")" = "$wanted" ] || continue
      interface=$(basename "$(dirname "$address_file")")
      break
    done
    test -n "$interface"
    sudo ip address flush dev "$interface"
    sudo ip address add "$2" dev "$interface"
    sudo ip link set dev "$interface" up
  ' -- "$mac" "$address"
}

install_nested_vm() {
  local machine=$1
  tar -C "$REPOSITORY_DIR" -cf - build/bin/vm integration/tests/registry-transfer \
    | outer_vm shell "$machine" -- tar -C /home/vm -xf -
  outer_vm shell "$machine" -- \
    sudo /home/vm/build/bin/vm host setup --apply --skip-deps --user-id 1000
  outer_vm shell "$machine" -- /usr/local/bin/vm setup
  outer_vm shell "$machine" -- /usr/local/bin/vm doctor
}

install_docker_credentials() {
  local machine=$1
  outer_vm shell "$machine" -- sh -ceu '
    install -d -m 0700 "$HOME/.docker"
    auth=$(printf "%s" "$1:$2" | base64 | tr -d "\n")
    umask 077
    printf "{\"auths\":{\"%s\":{\"auth\":\"%s\"}}}\n" "$3" "$auth" \
      >"$HOME/.docker/config.json"
    test ! -e "$HOME/.config/vm/registry-auth.json"
  ' -- "$REGISTRY_USERNAME" "$REGISTRY_PASSWORD" "$REGISTRY_HOST"
}

ensure_nested_identity() {
  local machine=$1 state_dir=$2
  outer_vm shell "$machine" -- sh -ceu '
    identity_dir="$1/ssh"
    if [ -f "$identity_dir/identity" ] && [ -f "$identity_dir/identity.pub" ]; then
      exit 0
    fi
    if [ -e "$identity_dir/identity" ] || [ -e "$identity_dir/identity.pub" ]; then
      echo "nested managed SSH identity is incomplete" >&2
      exit 1
    fi
    install -d -m 0700 "$identity_dir"
    ssh-keygen -q -t ed25519 -N "" -C vm-managed -f "$identity_dir/identity"
    chmod 0600 "$identity_dir/identity"
    chmod 0644 "$identity_dir/identity.pub"
  ' -- "$state_dir"
}

start_forwarder() {
  local machine=$1
  outer_vm shell "$machine" -- sudo systemd-run \
    --unit=vm-integration-registry-forward \
    --property=Restart=on-failure \
    /usr/bin/socat \
      TCP4-LISTEN:5000,bind=127.0.0.1,reuseaddr,fork \
      "TCP4:$REGISTRY_ADDRESS:5000"
}

if [[ "${VM_INTEGRATION_PACKER_LOG:-}" == 1 ]]; then
  export PACKER_LOG=1
fi

test -x "$REGISTRY_BINARY"
install -d -m 0700 "$VM_INTEGRATION_STATE_DIR"
outer_vm stack validate -f "$TEST_DIR/vm.yaml"
outer_vm stack up -f "$TEST_DIR/vm.yaml"

configure_address registry 02:00:00:92:00:10 10.92.0.10/24
configure_address builder 02:00:00:92:00:20 10.92.0.20/24
configure_address runner 02:00:00:92:00:30 10.92.0.30/24

tar -C "$REPOSITORY_DIR" -cf - build/bin/vm-integration-registry \
  | outer_vm shell registry -- tar -C /home/vm -xf -
outer_vm shell registry -- sudo systemd-run \
  --unit=vm-integration-registry \
  --property=Restart=on-failure \
  /home/vm/build/bin/vm-integration-registry \
    --listen 0.0.0.0:5000 \
    --storage /var/lib/vm-integration-registry \
    --username "$REGISTRY_USERNAME" \
    --password "$REGISTRY_PASSWORD"

install_nested_vm builder
install_nested_vm runner
ensure_nested_identity runner "$RUNNER_STATE"
start_forwarder builder
start_forwarder runner
install_docker_credentials builder
install_docker_credentials runner

for _ in $(seq 1 60); do
  if outer_vm shell builder -- curl -fsS \
      --user "$REGISTRY_USERNAME:$REGISTRY_PASSWORD" \
      "http://$REGISTRY_HOST/v2/" >/dev/null; then
    break
  fi
  sleep 1
done
outer_vm shell builder -- curl -fsS \
  --user "$REGISTRY_USERNAME:$REGISTRY_PASSWORD" \
  "http://$REGISTRY_HOST/v2/" >/dev/null

outer_vm shell builder -- /usr/local/bin/vm \
  --state-dir "$BUILDER_STATE" build \
  -t "$IMAGE_TAG" \
  /home/vm/integration/tests/registry-transfer/images/workload

expected_hash=$(outer_vm shell builder -- /usr/local/bin/vm \
  --state-dir "$BUILDER_STATE" image list --quiet)
if [[ ! "$expected_hash" =~ ^sha256:[0-9a-f]{64}$ ]]; then
  printf 'builder returned an invalid image hash: %s\n' "$expected_hash" >&2
  exit 1
fi
if ! manifest_digest=$(outer_vm shell builder -- /usr/local/bin/vm \
    --state-dir "$BUILDER_STATE" image push \
    "$IMAGE_TAG" "$REGISTRY_REFERENCE"); then
  printf 'registry-transfer: registry journal after failed push follows\n' >&2
  outer_vm shell registry -- sudo journalctl \
    --unit vm-integration-registry --no-pager --lines 200 >&2 || true
  exit 1
fi
if [[ ! "$manifest_digest" =~ ^sha256:[0-9a-f]{64}$ ]]; then
  printf 'builder returned an invalid registry manifest digest: %s\n' \
    "$manifest_digest" >&2
  exit 1
fi
printf '%s\n' "$expected_hash" >"$VM_INTEGRATION_STATE_DIR/expected-image-hash"
printf '%s\n' "$manifest_digest" >"$VM_INTEGRATION_STATE_DIR/expected-manifest-digest"
printf 'registry-transfer: builder published %s as %s\n' \
  "$expected_hash" "$manifest_digest"
