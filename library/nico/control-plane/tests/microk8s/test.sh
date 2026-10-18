#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_LIBRARY_TEST_VM_BINARY:?VM_LIBRARY_TEST_VM_BINARY is required}"
: "${VM_LIBRARY_TEST_STATE_DIR:?VM_LIBRARY_TEST_STATE_DIR is required}"
: "${VM_LIBRARY_TEST_HELPERS:?VM_LIBRARY_TEST_HELPERS is required}"

# shellcheck source=/dev/null
. "$VM_LIBRARY_TEST_HELPERS"

nico_library_image=${NICO_LIBRARY_IMAGE:-library/nico-dpf-amd64:latest}
nico_library_arch=${NICO_LIBRARY_ARCH:-x86_64}
nico_library_provisioning_mode=${NICO_LIBRARY_PROVISIONING_MODE:-dpf}

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
nico_dir=$(cd -- "$test_dir/../../build" && pwd)

vm() {
  "$VM_LIBRARY_TEST_VM_BINARY" --state-dir "$VM_LIBRARY_TEST_STATE_DIR" "$@"
}

sh "$test_dir/test-refresh-certificates.sh"
sh "$test_dir/test-enable-bootstrap-token-auth.sh"
sh "$test_dir/test-preload-core-image.sh"
sh "$test_dir/test-configure-api-rollout.sh"
sh "$test_dir/test-prepare-prereqs-values.sh"
bash "$test_dir/test-network-diagnostics.sh"

startup_test_dir=$(mktemp -d)
trap 'rm -rf -- "$startup_test_dir"' EXIT

cat >"$startup_test_dir/startup-step" <<'SCRIPT'
#!/bin/sh
set -eu
printf '%s' "$(basename "$0")" >>"$VM_NICO_STARTUP_TEST_LOG"
test "$#" -eq 0 || printf ' %s' "$*" >>"$VM_NICO_STARTUP_TEST_LOG"
printf '\n' >>"$VM_NICO_STARTUP_TEST_LOG"
SCRIPT
chmod +x "$startup_test_dir/startup-step"
for command in configure-runtime deps-first-boot configure-topology refresh-certificates; do
  cp "$startup_test_dir/startup-step" "$startup_test_dir/$command"
done
cat >"$startup_test_dir/systemctl" <<'SCRIPT'
#!/bin/sh
set -eu
printf 'systemctl %s\n' "$*" >>"$VM_NICO_STARTUP_TEST_LOG"
test "$*" = 'restart vm-nico-vault-unseal.service'
test "${VM_NICO_STARTUP_TEST_UNSEAL_FAIL:-false}" = false
SCRIPT
cat >"$startup_test_dir/microk8s-startup" <<'SCRIPT'
#!/bin/sh
set -eu
printf 'microk8s %s\n' "$*" >>"$VM_NICO_STARTUP_TEST_LOG"
case "$*" in
  'kubectl rollout status deployment/nico-api -n nico-system --timeout=900s'|\
  'kubectl rollout status deployment/nico-rest-api -n nico-rest --timeout=900s') ;;
  *) exit 1 ;;
esac
SCRIPT
chmod +x "$startup_test_dir/systemctl" "$startup_test_dir/microk8s-startup"

startup_log=$startup_test_dir/startup.log
startup_ready=$startup_test_dir/startup.ready
startup_serial=$startup_test_dir/startup.serial
VM_NICO_CONFIGURE_RUNTIME_COMMAND="$startup_test_dir/configure-runtime" \
VM_NICO_DEPS_FIRST_BOOT_COMMAND="$startup_test_dir/deps-first-boot" \
VM_NICO_CONFIGURE_TOPOLOGY_COMMAND="$startup_test_dir/configure-topology" \
VM_NICO_REFRESH_CERTIFICATES_COMMAND="$startup_test_dir/refresh-certificates" \
VM_NICO_MICROK8S_COMMAND="$startup_test_dir/microk8s-startup" \
VM_NICO_SYSTEMCTL_COMMAND="$startup_test_dir/systemctl" \
VM_NICO_READY_FILE="$startup_ready" \
VM_NICO_SERIAL_DEVICE="$startup_serial" \
VM_NICO_STARTUP_TEST_LOG="$startup_log" \
  sh "$nico_dir/first-boot.sh"
cat >"$startup_test_dir/startup.expected" <<'EOF'
configure-runtime
refresh-certificates
deps-first-boot
systemctl restart vm-nico-vault-unseal.service
configure-topology
microk8s kubectl rollout status deployment/nico-api -n nico-system --timeout=900s
microk8s kubectl rollout status deployment/nico-rest-api -n nico-rest --timeout=900s
EOF
cmp "$startup_test_dir/startup.expected" "$startup_log"
test -f "$startup_ready"
grep -Fxq 'VM-NICO-CONTROL-PLANE/1 READY' "$startup_serial"

: >"$startup_log"
rm -f -- "$startup_ready" "$startup_serial"
if VM_NICO_CONFIGURE_RUNTIME_COMMAND="$startup_test_dir/configure-runtime" \
    VM_NICO_DEPS_FIRST_BOOT_COMMAND="$startup_test_dir/deps-first-boot" \
    VM_NICO_CONFIGURE_TOPOLOGY_COMMAND="$startup_test_dir/configure-topology" \
    VM_NICO_REFRESH_CERTIFICATES_COMMAND="$startup_test_dir/refresh-certificates" \
    VM_NICO_MICROK8S_COMMAND="$startup_test_dir/microk8s-startup" \
    VM_NICO_SYSTEMCTL_COMMAND="$startup_test_dir/systemctl" \
    VM_NICO_READY_FILE="$startup_ready" \
    VM_NICO_SERIAL_DEVICE="$startup_serial" \
    VM_NICO_STARTUP_TEST_LOG="$startup_log" \
    VM_NICO_STARTUP_TEST_UNSEAL_FAIL=true \
      sh "$nico_dir/first-boot.sh"; then
  printf 'NICo first boot unexpectedly ignored Vault unseal failure\n' >&2
  exit 1
fi
test ! -e "$startup_ready"
grep -Fxq 'VM-NICO-CONTROL-PLANE/1 ERROR' "$startup_serial"
if grep -Fq 'microk8s ' "$startup_log"; then
  printf 'NICo first boot checked deployments after Vault unseal failure\n' >&2
  exit 1
fi
if grep -Fxq 'configure-topology' "$startup_log"; then
  printf 'NICo first boot configured topology after Vault unseal failure\n' >&2
  exit 1
fi

library_test_task 'validate NICo image layers' \
  validate_library_image_layers "$nico_library_image" 4 'NICo image'
library_test_task 'wait for MicroK8s readiness' library_test_vm_with_timeout 180 \
  shell nico -- /snap/bin/microk8s status --wait-ready
# The image readiness probe can pass while first boot is still finishing
# dependency setup. Wait for that workflow before asserting its final state.
library_test_task 'wait for NICo first-boot completion' library_test_vm_with_timeout 900 \
  shell nico -- sh -ceu '
    until test -f /run/vm-nico-microk8s-ready &&
          test -f /run/vm-nico-control-plane-ready; do
      sleep 2
    done
  '
library_test_task 'validate deployed NICo control plane' vm shell nico -- \
  env NICO_LIBRARY_ARCH="$nico_library_arch" \
      NICO_LIBRARY_PROVISIONING_MODE="$nico_library_provisioning_mode" sh -ceu '
  . /etc/os-release
  test "$VERSION_ID" = 26.04
  test "$(uname -m)" = "$NICO_LIBRARY_ARCH"
  snap list microk8s >/dev/null
  test -f /run/vm-nico-microk8s-ready
  test -f /run/vm-nico-control-plane-ready
  test -s /usr/share/nico/source-revision
  test -s /usr/share/nico/image-tag
  test "$(cat /usr/share/nico/provisioning-mode)" = "$NICO_LIBRARY_PROVISIONING_MODE"
  test -s /usr/share/nico/forge-scout
  test -x /usr/local/libexec/vm-nico-configure-runtime
  test -x /usr/local/libexec/vm-nico-configure-topology
  test -x /usr/local/libexec/vm-nico-prepare-core-values
  systemctl is-enabled --quiet vm-nico-configure-runtime.service
  systemctl is-active --quiet vm-nico-configure-runtime.service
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
  if [ "$NICO_LIBRARY_PROVISIONING_MODE" = dpf ]; then
    # Upstream setup creates the DPF resources during image provisioning.
    # No downstream activation helper defers their creation until first boot.
    test ! -e /usr/local/libexec/vm-nico-activate-dpf-site
    kubectl get namespace dpf-operator-system >/dev/null
    kubectl api-resources --api-group=provisioning.dpu.nvidia.com -o name |
      grep -Fx dpuclusters.provisioning.dpu.nvidia.com >/dev/null
    kubectl wait --for=condition=Available deployment --all \
      -n dpf-operator-system --timeout=60s >/dev/null
    kubectl get dpfoperatorconfig dpfoperatorconfig \
      -n dpf-operator-system >/dev/null
    kubectl get dpucluster carbide-dpf-cluster \
      -n dpf-operator-system >/dev/null
  fi
  systemctl is-active --quiet vm-nico-vault-unseal.service
  ip -4 address show dev nico-vm-admin | grep -Fq "192.168.49.250/24"
'

# Runtime networking is boot-scoped state. Prove that the image recreates both
# bridges when the same cloud-init instance starts again.
vm stop nico >/dev/null
vm start nico >/dev/null
library_test_task 'wait for NICo SSH after restart' \
  wait_for_guest_service nico sshd-vsock.socket
library_test_task 'validate NICo runtime networking after restart' vm shell nico -- sh -ceu '
  systemctl is-active --quiet vm-nico-configure-runtime.service
  ip -d link show dev nico-vm-admin | grep -q " bridge "
  ip -d link show dev nico-vm-fabric | grep -q " bridge "
  ip -4 address show dev nico-vm-admin | grep -Fq "192.168.49.250/24"
'
