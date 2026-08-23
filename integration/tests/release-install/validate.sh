#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_INTEGRATION_STATE_DIR:?VM_INTEGRATION_STATE_DIR is required}"
: "${VM_INTEGRATION_VM_BINARY:?VM_INTEGRATION_VM_BINARY is required}"
readonly VM_BINARY="$VM_INTEGRATION_VM_BINARY"
readonly GUEST_RELEASE_DIR="/home/vm/release-candidate"
readonly RUNTIME_STATE="/home/vm/integration/.state/release-install/runtime"
readonly SOURCE_REVISION="${VM_INTEGRATION_SOURCE_REVISION:-unknown}"

outer_vm() {
  "$VM_BINARY" --state-dir "$VM_INTEGRATION_STATE_DIR" "$@"
}

candidate_vm() {
  outer_vm shell candidate -- /usr/local/bin/vm \
    --state-dir "$RUNTIME_STATE" "$@"
}

release_version=$(outer_vm shell candidate -- sh -ceu '
  cd "$1"
  set -- vm-*-linux-amd64.tar.gz
  test "$#" -eq 1
  version=${1#vm-}
  printf "%s\n" "${version%-linux-amd64.tar.gz}"
' -- "$GUEST_RELEASE_DIR")
release_revision=$SOURCE_REVISION
if [[ ! "$release_revision" =~ ^[0-9a-f]{7,64}$ ]]; then
  release_revision="1111111111111111111111111111111111111111"
fi
version_json=$(outer_vm shell candidate -- /usr/local/bin/vm version --format json)
case "$version_json" in
  *"\"version\":\"$release_version\""*"\"revision\":\"$release_revision\""*"\"dirty\":false"*) ;;
  *)
    printf 'installed release has unexpected provenance: %s\n' "$version_json" >&2
    exit 1
    ;;
esac
outer_vm shell candidate -- systemctl --user is-active --quiet vm-daemon.service
candidate_vm stack ps \
  -f /home/vm/integration/tests/release-install/workload.yaml
candidate_vm shell workload -- \
  sh -ceu '
    test -f /run/vm-release-install-ready
    test "$(cat /etc/machine-id)"
    cloud-init status --wait >/dev/null
  '

candidate_vm kill workload
stopped=$(candidate_vm inspect workload)
if ! grep -Fq '"state": "stopped"' <<<"$stopped"; then
  printf 'release-install workload did not stop:\n%s\n' "$stopped" >&2
  exit 1
fi

candidate_vm start workload
for _ in $(seq 1 90); do
  if candidate_vm shell workload -- true >/dev/null 2>&1; then
    printf 'release-install: release binary force-stopped and restarted the imported workload.\n'
    exit 0
  fi
  sleep 2
done

printf 'release-install workload did not become reachable after restart\n' >&2
exit 1
