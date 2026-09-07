#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_LIBRARY_TEST_VM_BINARY:?VM_LIBRARY_TEST_VM_BINARY is required}"
: "${VM_LIBRARY_TEST_STATE_DIR:?VM_LIBRARY_TEST_STATE_DIR is required}"
: "${VM_LIBRARY_TEST_HELPERS:?VM_LIBRARY_TEST_HELPERS is required}"

# shellcheck source=/dev/null
. "$VM_LIBRARY_TEST_HELPERS"

nico_library_image=${NICO_LIBRARY_IMAGE:-library/nico-images-amd64:latest}
nico_library_arch=${NICO_LIBRARY_ARCH:-x86_64}
nico_host_arch=${NICO_LIBRARY_HOST_ARCH:-x86_64}

vm() {
  "$VM_LIBRARY_TEST_VM_BINARY" --state-dir "$VM_LIBRARY_TEST_STATE_DIR" "$@"
}

library_test_task 'validate NICo payload image layers' \
  validate_library_image_layers "$nico_library_image" 3 'NICo payload image'
library_test_task 'validate embedded NICo payloads' vm shell nico-images -- \
  env NICO_LIBRARY_ARCH="$nico_library_arch" \
      NICO_LIBRARY_HOST_ARCH="$nico_host_arch" sh -ceu '
  registry=http://localhost:32000/v2/nico
  verify_registry_tag() {
    repository=$1 tag=$2
    curl --fail --silent "$registry/$repository/tags/list" |
      python3 -c '\''import json, sys
payload = json.load(sys.stdin)
if sys.argv[1] not in payload.get("tags", []):
    raise SystemExit(f"missing registry tag {sys.argv[1]} in {payload}")'\'' "$tag"
  }

  test "$(uname -m)" = "$NICO_LIBRARY_ARCH"
  test -s /usr/share/nico/source-revision
  test -s /usr/share/nico/image-tag
  test -s /usr/share/nico/forge-scout
  test -x /usr/share/nico/forge-scout
  case "$NICO_LIBRARY_HOST_ARCH" in
    x86_64)
      for artifact in ipxe.efi scout.efi scout.squashfs; do
        test -s "/usr/share/nico/boot-artifacts/x86_64/$artifact"
      done
      ;;
    aarch64)
      test ! -e /usr/share/nico/boot-artifacts/x86_64
      ;;
    *) exit 2 ;;
  esac
  microk8s status --wait-ready >/dev/null
  curl --fail --silent http://localhost:32000/v2/ >/dev/null
  for image in \
      carbide-fmds forge-dhcp-server forge-dpu-agent \
      otelcol-contrib transceiver-exporter; do
    verify_registry_tag "$image" nico-local
  done
  for chart in nico-dhcp-server nico-dpu-agent nico-fmds nico-otelcol; do
    verify_registry_tag "$chart" 0.1.0
  done
'
