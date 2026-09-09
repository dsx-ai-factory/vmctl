#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
KUBECTL_BIN=${KUBECTL_BIN:-/snap/microk8s/current/kubectl}
KUBECONFIG=${KUBECONFIG:-$HOME/.kube/config}
# shellcheck source=/dev/null
. "$example_dir/host-platform.sh"
nico_local_select_host_platform

kube() {
  "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" "$@"
}

for network in bmc-admin fabric host-link-1 host-link-2 host-link-3; do
  "$VM_BIN" network inspect --format json "$network" |
    jq -e --arg network "$network" \
      '.network.name == $network and .network.namespace_pid > 0' >/dev/null
done

stack_ps=$("$VM_BIN" stack -f "$example_dir/vm.yaml" ps)
running_count=$(printf '%s\n' "$stack_ps" | awk 'NR > 1 && $1 ~ /^nico-local-/ && $2 == "running" { count++ } END { print count + 0 }')
[ "$running_count" -eq 13 ] || {
  echo "NICo local stack has $running_count running VMs, expected 13" >&2
  printf '%s\n' "$stack_ps" >&2
  exit 1
}

for deployment in nico-pxe nico-dhcp nico-bmc-proxy nico-api; do
  kube rollout status deployment/"$deployment" -n nico-system --timeout=2m >/dev/null
done
kube rollout status deployment/nico-local-dhcp-relay -n nico-system --timeout=2m >/dev/null

[ "$(kube get configmap nico-pxe-env-config -n nico-system -o jsonpath='{.data.CARBIDE_STATIC_PXE_URL}')" = \
  "http://192.168.49.201:8080" ] || {
  echo "nico-pxe CARBIDE_STATIC_PXE_URL is not the local PXE .201 address" >&2
  exit 1
}
for service in nico-pxe-external nico-pxe-external-80; do
  [ "$(kube get service "$service" -n nico-system -o jsonpath='{.spec.type}')" = "ClusterIP" ] || {
    echo "$service must be ClusterIP while NICo is attached to the local VM networks" >&2
    exit 1
  }
done
site_config=$(kube get configmap nico-api-site-config-files -n nico-system \
  -o jsonpath='{.data.nico-api-site-config\.toml}')
printf '%s\n' "$site_config" | grep -Eq '^tpm_required[[:space:]]*=[[:space:]]*false$' || {
  echo "NICo site config must set tpm_required = false for the TPM-less local host VMs" >&2
  exit 1
}
printf '%s\n' "$site_config" | grep -Eq '^use_vpc_vrf_loopback[[:space:]]*=[[:space:]]*true$' || {
  echo "NICo site config must allocate the FNN per-VPC DPU loopbacks" >&2
  exit 1
}

check_attachment() {
  deployment=$1
  interface=$2
  address=$3
  pod=$(kube get pods -n nico-system -l "app.kubernetes.io/name=$deployment" -o jsonpath='{.items[0].metadata.name}')
  kube get pod "$pod" -n nico-system -o jsonpath='{.metadata.annotations.k8s\.v1\.cni\.cncf\.io/network-status}' |
    jq -e --arg interface "$interface" --arg address "$address" \
      'any(.[]; .interface == $interface and any(.ips[]?; . == $address))' >/dev/null
  printf '%s\n' "$pod"
}

dhcp_pod=$(check_attachment nico-dhcp bmcadmin 192.168.49.200)
check_attachment nico-dhcp bmcadmin 192.168.50.200 >/dev/null
proxy_pod=$(check_attachment nico-bmc-proxy bmcadmin 192.168.49.210)
check_attachment nico-bmc-proxy bmcadmin 192.168.50.210 >/dev/null
pxe_pod=$(check_attachment nico-pxe bmcadmin 192.168.49.231)
check_attachment nico-pxe bmcadmin 192.168.49.201 >/dev/null
check_attachment nico-pxe bmcadmin 192.168.50.231 >/dev/null
check_attachment nico-pxe bmcadmin 192.168.50.201 >/dev/null
test "$(kube get pod "$pxe_pod" -n nico-system \
  -o jsonpath='{.spec.containers[?(@.name=="nico-local-pxe-http-80")].env[?(@.name=="PXE_BIND_PORT")].value}')" = 80
api_pod=$(check_attachment nico-api fabric 10.120.0.176)
check_attachment nico-api bmcadmin 192.168.50.176 >/dev/null
check_attachment nico-api bmcadmin 192.168.49.176 >/dev/null
relay_pod=$(check_attachment nico-local-dhcp-relay bmcadmin 192.168.50.1)
check_attachment nico-local-dhcp-relay bmcadmin 192.168.49.1 >/dev/null

for artifact in ipxe.efi qcow-imager.efi scout.efi scout.squashfs; do
  kube exec -n nico-system "$pxe_pod" -- test -s "/forge-boot-artifacts/blobs/internal/aarch64/$artifact"
done
if [ "$NICO_LOCAL_HOST_ARCH" = x86_64 ]; then
  for artifact in ipxe.efi scout.efi scout.squashfs; do
    kube exec -n nico-system "$pxe_pod" -- test -s "/forge-boot-artifacts/blobs/internal/x86_64/$artifact"
  done
else
  kube exec -n nico-system "$pxe_pod" -- \
    test ! -e /forge-boot-artifacts/blobs/internal/x86_64
fi
kube exec -n nico-system "$pxe_pod" -- sh -ceu '
  dpu_root=/forge-boot-artifacts/blobs/internal/dpu-image
  test -s "$dpu_root/manifest.json"
  top_hash=$(cat "$dpu_root/top-hash")
  top_digest=${top_hash#sha256:}
  case "$top_digest" in *[!0-9a-f]*|"") exit 1 ;; esac
  test "${#top_digest}" -eq 64
  test -s "$dpu_root/layers/$top_digest/disk.qcow2"
'

# DHCP leases, Redfish readiness, the DPU image install, and agent enrollment
# are intentionally checked after Expected Machines are registered. NICo does
# not offer the necessary leases before onboarding.
: "$dhcp_pod"
: "$proxy_pod"
: "$api_pod"
: "$relay_pod"
echo "13 VMs, guest-local Multus attachments, native host PXE, and fake-DPU artifacts are healthy"
