#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_LIBRARY_TEST_VM_BINARY:?VM_LIBRARY_TEST_VM_BINARY is required}"
: "${VM_LIBRARY_TEST_STATE_DIR:?VM_LIBRARY_TEST_STATE_DIR is required}"
: "${VM_LIBRARY_TEST_HELPERS:?VM_LIBRARY_TEST_HELPERS is required}"

# shellcheck source=/dev/null
. "$VM_LIBRARY_TEST_HELPERS"

vm() {
  "$VM_LIBRARY_TEST_VM_BINARY" --state-dir "$VM_LIBRARY_TEST_STATE_DIR" "$@"
}

library_test_task 'validate NICo dependency image layers' \
  validate_library_image_layers library/nico-deps:latest 2 'NICo dependency image'
library_test_task 'validate NICo dependency toolchain' vm shell nico-deps -- sh -ceu '
  . /etc/os-release
  test "$VERSION_ID" = 26.04
  test "$(uname -m)" = x86_64
  test -f /run/vm-nico-microk8s-ready
  microk8s status --wait-ready >/dev/null
  microk8s kubectl get deployment coredns -n kube-system >/dev/null
  microk8s kubectl get storageclass microk8s-hostpath >/dev/null
  microk8s kubectl get customresourcedefinition network-attachment-definitions.k8s.cni.cncf.io >/dev/null
  kubectl version --client >/dev/null
  helm version --short >/dev/null
  curl --fail --silent http://localhost:32000/v2/ >/dev/null
'
