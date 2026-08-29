#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_LIBRARY_TEST_VM_BINARY:?VM_LIBRARY_TEST_VM_BINARY is required}"
: "${VM_LIBRARY_TEST_STATE_DIR:?VM_LIBRARY_TEST_STATE_DIR is required}"

vm() {
  "$VM_LIBRARY_TEST_VM_BINARY" --state-dir "$VM_LIBRARY_TEST_STATE_DIR" "$@"
}

layer_output=$(vm image layers library/nico-lab)
mapfile -t layers <<<"$layer_output"
[[ ${#layers[@]} -eq 5 ]] || {
  printf 'NICo lab image has %s layers; expected 5.\n' "${#layers[@]}" >&2
  exit 1
}

vm shell nico-lab -- sh -ceu '
  test -x /usr/share/nico-local/provision-lab.sh
  test -x /usr/share/nico-local/attach-nico.sh
  test -x /usr/share/nico-local/boot-artifacts/nico-local-tftpd
  test -x /usr/share/nico-local/boot-artifacts/disk-imaging.sh
  test -f /usr/share/nico-local/k8s/pxe-patch.json
  test ! -e /tmp/nico-local-dpu-image.vmi
  /snap/bin/microk8s status --wait-ready >/dev/null
  curl --fail --silent --show-error \
    http://127.0.0.1:32000/v2/nico/nvmetal-carbide/tags/list | \
    jq -e '\''any(.tags[]?; . == "nico-local-pxe-artifacts")'\'' >/dev/null
  curl --fail --silent --show-error \
    http://127.0.0.1:32000/v2/nico/bmc-mock/tags/list | \
    jq -e '\''any(.tags[]?; . == "nico-local")'\'' >/dev/null
'
