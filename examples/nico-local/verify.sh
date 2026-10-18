#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$example_dir/topology.sh"
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$(command -v vm || true)}
KUBECTL_BIN=${KUBECTL_BIN:-/snap/microk8s/current/kubectl}
KUBECONFIG=${KUBECONFIG:-$HOME/.kube/config}
# shellcheck source=/dev/null
. "$example_dir/host-platform.sh"
nico_local_select_host_platform

kube() {
  timeout --kill-after=5s 130s "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" --request-timeout=120s "$@"
}

for network in \
  nico-local-dpf-admin \
  nico-local-dpf-oob-underlay \
  nico-local-dpf-fabric \
  $(for number in $host_numbers; do
    printf 'nico-local-dpf-uplink-%s nico-local-dpf-uplink-%sb nico-local-dpf-host-link-%s\n' "$number" "$number" "$number"
  done); do
  timeout --kill-after=5s 30s "$VM_BIN" network inspect --format json "$network" |
    jq -e --arg network "$network" \
      '.network.name == $network and .network.namespace_pid > 0' >/dev/null
done

stack_ps=$(timeout --kill-after=5s 30s "$VM_BIN" stack -f "$stack_file" ps)
running_count=$(printf '%s\n' "$stack_ps" | awk 'NR > 1 && $1 ~ /^nico-local-dpf-/ && $2 == "running" { count++ } END { print count + 0 }')
expected_count=$((2 + 4 * NICO_LOCAL_HOST_COUNT))
[ "$running_count" -eq "$expected_count" ] || {
  echo "NICo local stack has $running_count running VMs, expected $expected_count" >&2
  printf '%s\n' "$stack_ps" >&2
  exit 1
}

for deployment in nico-pxe nico-dhcp nico-bmc-proxy nico-api; do
  kube rollout status deployment/"$deployment" -n nico-system --timeout=2m >/dev/null
done
kube rollout status deployment/nico-local-dhcp-relay -n nico-system --timeout=2m >/dev/null

[ "$(kube get configmap nico-pxe-env-config -n nico-system -o jsonpath='{.data.CARBIDE_STATIC_PXE_URL}')" = \
  "http://192.168.51.201:8080" ] || {
  echo "nico-pxe CARBIDE_STATIC_PXE_URL is not the local PXE .201 address" >&2
  exit 1
}
for service in nico-pxe-external nico-pxe-external-80; do
  [ "$(kube get service "$service" -n nico-system -o jsonpath='{.spec.type}')" = "LoadBalancer" ] || {
    echo "$service must expose routed PXE through MetalLB" >&2
    exit 1
  }
  [ "$(kube get service "$service" -n nico-system -o jsonpath='{.spec.externalTrafficPolicy}')" = "Local" ] || {
    echo "$service must preserve the boot client's source IP" >&2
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
printf '%s\n' "$site_config" | grep -Eq '^\[dpf\.deployments\.bf3\]$' || {
  echo "NICo site config does not select the built DPU BFB" >&2
  exit 1
}
printf '%s\n' "$site_config" | grep -Eq '^bfb_url[[:space:]]*=[[:space:]]*"http://nico-pxe-external\.nico-system\.svc\.cluster\.local:8080/public/blobs/internal/dpu-image/layers/[0-9a-f]{64}/disk\.bfb"$' || {
  echo "NICo site config has an invalid DPU BFB URL" >&2
  exit 1
}

check_attachment() {
  deployment=$1
  interface=$2
  address=$3
  pod=$(kube get pods -n nico-system -l "app.kubernetes.io/name=$deployment" -o jsonpath='{.items[0].metadata.name}') || return
  kube get pod "$pod" -n nico-system -o jsonpath='{.metadata.annotations.k8s\.v1\.cni\.cncf\.io/network-status}' |
    jq -e --arg interface "$interface" --arg address "$address" \
      'any(.[]; .interface == $interface and any(.ips[]?; . == $address))' >/dev/null || return
  printf '%s\n' "$pod"
}

dhcp_pod=$(check_attachment nico-dhcp admin 192.168.49.200)
check_attachment nico-dhcp oob 192.168.50.200 >/dev/null
proxy_pod=$(check_attachment nico-bmc-proxy oob 192.168.50.210)
pxe_pod=$(check_attachment nico-pxe oob 192.168.50.231)
kube get pod "$pxe_pod" -n nico-system -o jsonpath='{.metadata.annotations.k8s\.v1\.cni\.cncf\.io/network-status}' |
  jq -e 'all(.[]; .interface != "admin")' >/dev/null
check_attachment nico-pxe oob 192.168.50.201 >/dev/null
test "$(kube get pod "$pxe_pod" -n nico-system \
  -o jsonpath='{.spec.containers[?(@.name=="nico-local-pxe-http-80")].env[?(@.name=="PXE_BIND_PORT")].value}')" = 80
api_pod=$(check_attachment nico-api fabric 10.120.0.176)
check_attachment nico-api oob 192.168.50.176 >/dev/null
kube get pod "$api_pod" -n nico-system -o jsonpath='{.metadata.annotations.k8s\.v1\.cni\.cncf\.io/network-status}' |
  jq -e 'all(.[]; .interface != "admin")' >/dev/null
relay_pod=$(check_attachment nico-local-dhcp-relay oob 192.168.50.1)
check_attachment nico-local-dhcp-relay admin 192.168.49.1 >/dev/null

for artifact in ipxe.efi qcow-imager.efi dpu-qcow-imager.efi scout.efi; do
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
kube exec -n nico-system "$pxe_pod" -- sh -ec '
  root=/forge-boot-artifacts/blobs/internal/dpu-image
  test -s "$root/top-hash"
  test -s "$root/layer-sha256"
  digest=$(sed "s/^sha256://" "$root/top-hash")
  case "$digest" in *[!0-9a-f]*|"") exit 1;; esac
  test "${#digest}" -eq 64
  test -s "$root/layers/$digest/disk.bfb"
  test ! -e "$root/layers/$digest/disk.qcow2"

  root=/forge-boot-artifacts/blobs/internal/host-image
  test -s "$root/top-hash"
  test -s "$root/layer-sha256"
  digest=$(sed "s/^sha256://" "$root/top-hash")
  case "$digest" in *[!0-9a-f]*|"") exit 1;; esac
  test "${#digest}" -eq 64
  test -s "$root/layers/$digest/disk.qcow2"
'
# DHCP leases, Redfish readiness, DPF node enrollment, and service scheduling
# are intentionally checked after Expected Machines are registered.
: "$dhcp_pod"
: "$proxy_pod"
: "$api_pod"
: "$relay_pod"
echo "$expected_count VMs, split admin/OOB Multus attachments, routed fabric, host Scout, and DPF prerequisites are healthy"
