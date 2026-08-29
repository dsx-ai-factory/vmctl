#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_LIBRARY_TEST_VM_BINARY:?VM_LIBRARY_TEST_VM_BINARY is required}"
: "${VM_LIBRARY_TEST_STATE_DIR:?VM_LIBRARY_TEST_STATE_DIR is required}"

vm() {
  "$VM_LIBRARY_TEST_VM_BINARY" --state-dir "$VM_LIBRARY_TEST_STATE_DIR" "$@"
}

layer_output=$(vm image layers library/nico)
mapfile -t layers <<<"$layer_output"
[[ ${#layers[@]} -eq 4 ]] || { printf 'NICo image has %s layers; expected 4.\n' "${#layers[@]}" >&2; exit 1; }

vm shell nico -- sh -ceu '
  . /etc/os-release
  test "$VERSION_ID" = 26.04
  test "$(uname -m)" = x86_64
  snap list microk8s >/dev/null
  /snap/bin/microk8s status --wait-ready >/dev/null
  test -f /run/vm-nico-microk8s-ready
  test -f /run/vm-nico-control-plane-ready
  test -s /usr/share/nico/source-revision
  test -s /usr/share/nico/image-tag
  test -s /usr/share/nico/forge-scout
  test -x /usr/local/libexec/vm-nico-configure-runtime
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
  kubectl get namespace nico-system >/dev/null
  kubectl rollout status deployment/nico-api -n nico-system --timeout=30s >/dev/null
  kubectl rollout status deployment/nico-rest-api -n nico-rest --timeout=30s >/dev/null
  systemctl is-active --quiet vm-nico-vault-unseal.service
  ip -4 address show dev nico-vm-admin | grep -Fq "192.168.49.250/24"
'
