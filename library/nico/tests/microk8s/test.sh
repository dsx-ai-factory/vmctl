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

library_test_task 'validate NICo image layers' \
  validate_library_image_layers library/nico 2 'NICo image'
library_test_task 'wait for MicroK8s readiness' library_test_vm_with_timeout 180 \
  shell nico -- /snap/bin/microk8s status --wait-ready
library_test_task 'validate NICo development image' vm shell nico -- sh -ceu '
  . /etc/os-release
  test "$VERSION_ID" = 26.04
  test "$(uname -m)" = x86_64
  snap list microk8s >/dev/null
  test -f /run/vm-nico-microk8s-ready
  test -x /usr/local/libexec/vm-nico-prepare-certificate-refresh
  test -x /usr/local/libexec/vm-nico-refresh-certificates
  test "$(stat -c %U:%G /home/vm/.kube/config)" = vm:vm
  test "$(stat -c %a /home/vm/.kube/config)" = 600
  id -nG vm | tr " " "\n" | grep -Fx microk8s >/dev/null
  test "$(sysctl -n net.bridge.bridge-nf-call-iptables)" = 1
  test "$(sysctl -n net.bridge.bridge-nf-call-ip6tables)" = 1
  test "$(sysctl -n net.ipv4.ip_forward)" = 1
  kubectl wait --for=condition=Ready nodes --all --timeout=30s >/dev/null
  kubectl get deployment coredns -n kube-system >/dev/null
  kubectl get storageclass microk8s-hostpath >/dev/null
  kubectl get customresourcedefinition network-attachment-definitions.k8s.cni.cncf.io >/dev/null
  helm version --short >/dev/null
  if kubectl get namespace nico-system >/dev/null 2>&1; then
    echo "reusable NICo image must not contain a deployed NICo control plane" >&2
    exit 1
  fi
'
