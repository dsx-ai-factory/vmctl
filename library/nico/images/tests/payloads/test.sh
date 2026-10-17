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

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
bash "$test_dir/test-cleanup-x86-pxe.sh"
bash "$test_dir/test-cleanup-build-registry.sh"
bash "$test_dir/test-build-dpf-services.sh"
python3 "$test_dir/test-fmds-platform.py"
python3 "$test_dir/test-fmds-routing.py"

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
      test ! -e /var/cache/nico-x86-pxe/cargo
      test ! -e /var/cache/nico-x86-pxe/sccache
      test ! -e /opt/nico/pxe/.mkosi-package-cache
      test ! -e /opt/nico/pxe/static/blobs/internal/x86_64
      test -s /opt/nico/pxe/mkosi/bin/mkosi
      test -d /opt/nico/pxe/mkosi.profiles/scout-oss-aarch64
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
library_test_task 'validate collected NICo registry references' \
  vm shell nico-images -- python3 - <"$test_dir/verify-registry.py"
library_test_task 'validate FMDS routing executable in its runtime image' \
  vm shell nico-images -- sudo docker run --rm --platform linux/arm64 --pull=always --network none --cap-drop=ALL \
    --entrypoint /busybox/sh localhost:32000/nico/carbide-fmds:nico-local \
    -ec 'test -x "$(command -v ip)"'
library_test_task 'validate FMDS routing against an ARM kernel' \
  env NICO_LIBRARY_ARCH="$nico_library_arch" bash "$test_dir/check-fmds-routing.sh"

library_test_task 'validate DHCP chart command in the upstream runtime image' \
  vm shell nico-images -- sudo docker run --rm --platform linux/arm64 --pull=always --network none --cap-drop=ALL \
    --entrypoint /busybox/sh localhost:32000/nico/forge-dhcp-server:nico-local \
    -ec 'exec /var/support/forge-dhcp/bin/forge-dhcp-server --help'
