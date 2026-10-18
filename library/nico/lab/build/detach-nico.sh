#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

environment_file=${VM_NICO_ENVIRONMENT_FILE:-/etc/vm/environment}
. "$environment_file"

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
KUBECTL_BIN=${KUBECTL_BIN:-/snap/microk8s/current/kubectl}
KUBECONFIG=${KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
: "${NICO_LOCAL_PXE_ADMIN_ORIGIN:?NICO_LOCAL_PXE_ADMIN_ORIGIN is required}"
STATIC_PXE_URL=${NICO_LOCAL_STATIC_PXE_URL:-$NICO_LOCAL_PXE_ADMIN_ORIGIN}

kube() {
  "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" "$@"
}

kube delete deployment/nico-local-dhcp-relay configmap/nico-local-dhcp-relay \
  configmap/nico-local-pxe-autoexec \
  -n nico-system --ignore-not-found >/dev/null

kube patch deployment nico-pxe -n nico-system --type strategic -p '
  {"spec":{"template":{"spec":{
    "initContainers":[{"name":"nico-local-pxe-artifacts","$patch":"delete"}],
    "containers":[
      {"name":"nico-local-tftp","$patch":"delete"},
      {"name":"nico-local-pxe-http-80","$patch":"delete"},
      {"name":"nico-pxe","volumeMounts":[{"mountPath":"/forge-boot-artifacts","$patch":"delete"}]}
    ],
    "volumes":[
      {"name":"nico-local-boot-artifacts","$patch":"delete"},
      {"name":"nico-local-pxe-autoexec","$patch":"delete"}
    ]
  }}}}
' >/dev/null

kube get configmap nico-pxe-env-config -n nico-system -o json |
  jq --arg url "$STATIC_PXE_URL" '
    if .data.CARBIDE_STATIC_PXE_URL == $url then
      del(.data.CARBIDE_STATIC_PXE_URL)
    else . end
  ' | kube apply -f - >/dev/null

kube get configmap nico-dhcp-config -n nico-system -o json |
  jq '.data["kea_config.json"] |= (fromjson | .Dhcp4["interfaces-config"].interfaces = ["eth0"] | tojson)' |
  kube apply -f - >/dev/null

for deployment in nico-pxe nico-dhcp nico-bmc-proxy nico-api; do
  kube patch deployment "$deployment" -n nico-system --type json -p '
    [{"op":"remove","path":"/spec/template/metadata/annotations/k8s.v1.cni.cncf.io~1networks"}]
  ' >/dev/null 2>&1 || true
done
kube patch deployment nico-pxe -n nico-system --type merge \
  -p '{"spec":{"strategy":{"type":"RollingUpdate","rollingUpdate":{"maxSurge":"25%","maxUnavailable":"25%"}}}}' >/dev/null
kube patch deployment nico-dhcp -n nico-system --type merge \
  -p '{"spec":{"strategy":{"type":"RollingUpdate","rollingUpdate":{"maxSurge":"25%","maxUnavailable":"25%"}}}}' >/dev/null
kube patch deployment nico-api -n nico-system --type merge \
  -p '{"spec":{"strategy":{"type":"RollingUpdate","rollingUpdate":{"maxSurge":"25%","maxUnavailable":"25%"}}}}' >/dev/null
kube patch deployment nico-bmc-proxy -n nico-system --type merge \
  -p '{"spec":{"replicas":2,"strategy":{"type":"RollingUpdate","rollingUpdate":{"maxSurge":1,"maxUnavailable":0}}}}' >/dev/null

for deployment in nico-pxe nico-dhcp nico-bmc-proxy nico-api; do
  kube rollout status deployment/"$deployment" -n nico-system --timeout=8m
done
for service in nico-pxe-external nico-pxe-external-80; do
  kube patch service "$service" -n nico-system --type merge \
    -p '{"spec":{"type":"LoadBalancer"}}' >/dev/null
done
kube delete -f "$example_dir/k8s/networks.yaml" --ignore-not-found
echo "removed NICo Multus attachments and the local PXE artifact injection"
