#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

mode=activate
case "$#" in
  0) ;;
  1)
    case "$1" in
      --prepare-control-plane) mode=prepare ;;
      --image-build) mode=image ;;
      *) echo "usage: $0 [--prepare-control-plane|--image-build]" >&2; exit 2 ;;
    esac
    ;;
  *)
    echo "usage: $0 [--prepare-control-plane|--image-build]" >&2
    exit 2
    ;;
esac

environment_file=${VM_NICO_ENVIRONMENT_FILE:-/etc/vm/environment}
set -a
. "$environment_file"
set +a

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
KUBECTL_BIN=${KUBECTL_BIN:-/snap/microk8s/current/kubectl}
KUBECONFIG=${KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
PXE_ARTIFACT_IMAGE=${NICO_LOCAL_PXE_ARTIFACT_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts}
RENDER_TEMPLATE=${NICO_LOCAL_RENDER_TEMPLATE:-/usr/local/libexec/nico-local-render-template}
IMAGE_ATTACHMENTS=${NICO_LOCAL_IMAGE_ATTACHMENTS_FILE:-/usr/share/nico-local/image-attachments-ready}
PREPARED_MARKER=${NICO_LOCAL_PREPARED_MARKER:-/var/lib/vm/nico-local-control-plane-prepared}

: "${NICO_LOCAL_PXE_ADMIN_ORIGIN:?NICO_LOCAL_PXE_ADMIN_ORIGIN is required}"
: "${NICO_SITE_BMC_PREFIX:?NICO_SITE_BMC_PREFIX is required}"
: "${NICO_SITE_PXE_VIP:?NICO_SITE_PXE_VIP is required}"
: "${NICO_LOCAL_DHCP_ADMIN_ADDRESS:?NICO_LOCAL_DHCP_ADMIN_ADDRESS is required}"
: "${NICO_LOCAL_DHCP_BMC_ADDRESS:?NICO_LOCAL_DHCP_BMC_ADDRESS is required}"
: "${NICO_LOCAL_BMC_PROXY_BMC_ADDRESS:?NICO_LOCAL_BMC_PROXY_BMC_ADDRESS is required}"
: "${NICO_LOCAL_PXE_ADMIN_TFTP_ADDRESS:?NICO_LOCAL_PXE_ADMIN_TFTP_ADDRESS is required}"
: "${NICO_LOCAL_PXE_ADMIN_HTTP_ADDRESS:?NICO_LOCAL_PXE_ADMIN_HTTP_ADDRESS is required}"
: "${NICO_LOCAL_PXE_BMC_TFTP_ADDRESS:?NICO_LOCAL_PXE_BMC_TFTP_ADDRESS is required}"
: "${NICO_LOCAL_PXE_BMC_HTTP_ADDRESS:?NICO_LOCAL_PXE_BMC_HTTP_ADDRESS is required}"
: "${NICO_LOCAL_API_FABRIC_ADDRESS:?NICO_LOCAL_API_FABRIC_ADDRESS is required}"
: "${NICO_LOCAL_API_ADMIN_ADDRESS:?NICO_LOCAL_API_ADMIN_ADDRESS is required}"
: "${NICO_LOCAL_API_BMC_ADDRESS:?NICO_LOCAL_API_BMC_ADDRESS is required}"
: "${NICO_LOCAL_RELAY_ADMIN_IP:?NICO_LOCAL_RELAY_ADMIN_IP is required}"
: "${NICO_SITE_UNBOUND_VIP:?NICO_SITE_UNBOUND_VIP is required}"
: "${NICO_LOCAL_RELAY_BMC_IP:?NICO_LOCAL_RELAY_BMC_IP is required}"
: "${NICO_LOCAL_RELAY_ADMIN_ADDRESS:?NICO_LOCAL_RELAY_ADMIN_ADDRESS is required}"
: "${NICO_LOCAL_RELAY_BMC_ADDRESS:?NICO_LOCAL_RELAY_BMC_ADDRESS is required}"
: "${NICO_LOCAL_HOST_LEASES:?NICO_LOCAL_HOST_LEASES is required}"
: "${NICO_LOCAL_PXE_BMC_TFTP_IP:?NICO_LOCAL_PXE_BMC_TFTP_IP is required}"
: "${NICO_LOCAL_PXE_BMC_BOOT_URL:?NICO_LOCAL_PXE_BMC_BOOT_URL is required}"
: "${NICO_LOCAL_HOST_ARCH:?NICO_LOCAL_HOST_ARCH is required}"

NICO_LOCAL_PXE_ADMIN_TFTP_IP=${NICO_LOCAL_PXE_ADMIN_TFTP_ADDRESS%/*}
export NICO_LOCAL_PXE_ADMIN_TFTP_IP

X86_PXE_BOOT_URL=${NICO_LOCAL_X86_PXE_BOOT_URL:-${NICO_LOCAL_PXE_ADMIN_ORIGIN%/}/public/blobs/internal/x86_64/ipxe.efi}
ARM_PXE_BOOT_URL=${NICO_LOCAL_ARM_PXE_BOOT_URL:-${NICO_LOCAL_PXE_ADMIN_ORIGIN%/}/public/blobs/internal/aarch64/ipxe.efi}
STATIC_PXE_URL=${NICO_LOCAL_STATIC_PXE_URL:-$NICO_LOCAL_PXE_ADMIN_ORIGIN}
LEGACY_STATIC_PXE_URL=${NICO_LOCAL_LEGACY_STATIC_PXE_URL:-}

kube() {
  "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" "$@"
}

quiesce_deployment() {
  namespace=$1
  deployment=$2
  kube scale deployment/"$deployment" -n "$namespace" --replicas=0 >/dev/null
  kube delete pod -n "$namespace" \
    -l "app.kubernetes.io/name=$deployment" \
    --ignore-not-found --grace-period=0 --force --wait=true >/dev/null
}

ready_pod() {
  deployment=$1
  kube get pods -n nico-system -l "app.kubernetes.io/name=$deployment" -o json |
    jq -er '
      [.items[] |
        select(.status.phase == "Running") |
        select(any(.status.conditions[]?; .type == "Ready" and .status == "True"))
      ] | sort_by(.metadata.creationTimestamp) | last | .metadata.name
    '
}

validate_discovery_mode() {
  # This controls NICo's discovery identity path, not BMC TLS validation.
  # DPF uses the normal source-IP path; the separate PXE example still uses
  # NICo's integration-test discovery mode.
  case "$1" in
    dpf) expected_discovery=false ;;
    pxe) expected_discovery=true ;;
    *) echo "NICo image provisioning mode must be dpf or pxe" >&2; return 1 ;;
  esac
  printf '%s\n' "$2" | grep -E \
    "^[[:space:]]*allow_insecure_discovery[[:space:]]*=[[:space:]]*$expected_discovery[[:space:]]*(#.*)?$" >/dev/null || {
    echo "NICo site config has the wrong discovery mode" >&2
    echo "  provisioning mode: $1" >&2
    echo "  expected setting: allow_insecure_discovery = $expected_discovery" >&2
    echo "  hint: render the site configuration for this image's provisioning mode" >&2
    return 1
  }
}

kube get crd network-attachment-definitions.k8s.cni.cncf.io >/dev/null 2>&1 || {
  echo "Multus is not enabled; run 'sudo microk8s enable multus' and retry" >&2
  exit 1
}
split_oob=false
if [ -n "${NICO_OOB_MAC:-}" ]; then split_oob=true; fi
# Definitions can be captured with all applications stopped. The actual VM
# bridges only exist at boot and must be checked before starting those pods.
if [ "$mode" != image ]; then
  for bridge in nico-vm-admin nico-vm-fabric; do
    ip link show "$bridge" >/dev/null || exit 1
  done
  if [ "$split_oob" = true ]; then
    ip link show nico-vm-oob >/dev/null || exit 1
  fi
fi
site_config=$(kube get configmap nico-api-site-config-files -n nico-system \
  -o jsonpath='{.data.nico-api-site-config\.toml}')
printf '%s\n' "$site_config" | grep -F "prefix = \"$NICO_SITE_BMC_PREFIX\"" >/dev/null || {
  echo "NICo site config is missing the $NICO_SITE_BMC_PREFIX BMC underlay; see README.md" >&2
  exit 1
}
provisioning_mode_file=${NICO_LOCAL_PROVISIONING_MODE_FILE:-/usr/share/nico/provisioning-mode}
provisioning_mode=$(cat "$provisioning_mode_file")
validate_discovery_mode "$provisioning_mode" "$site_config"

if [ "$mode" = activate ]; then
  [ -f "$PREPARED_MARKER" ] || {
    echo "NICo-local control plane was not prepared during first boot" >&2
    echo "  expected marker: $PREPARED_MARKER" >&2
    echo "  hint: inspect the control-plane first-boot service" >&2
    exit 1
  }

  # A repeated activation first removes any stale stateless pod, then creates
  # exactly one replacement for each discovery service.
  for deployment in nico-pxe nico-dhcp nico-bmc-proxy nico-local-dhcp-relay; do
    quiesce_deployment nico-system "$deployment"
  done
  for deployment in nico-pxe nico-dhcp nico-bmc-proxy nico-local-dhcp-relay; do
    kube scale deployment/"$deployment" -n nico-system --replicas=1 >/dev/null
  done
  for deployment in nico-pxe nico-dhcp nico-bmc-proxy nico-api nico-local-dhcp-relay; do
    kube rollout status deployment/"$deployment" -n nico-system --timeout=8m
  done
  kube rollout status deployment/nico-rest-api -n nico-rest --timeout=8m

  for deployment in nico-pxe nico-dhcp nico-bmc-proxy nico-api; do
    pod=$(ready_pod "$deployment")
    kube get pod "$pod" -n nico-system -o jsonpath='{.metadata.annotations.k8s\.v1\.cni\.cncf\.io/network-status}' | jq -e 'length >= 2' >/dev/null
  done

  relay_pod=$(ready_pod nico-local-dhcp-relay)
  relay_network_status=$(kube get pod "$relay_pod" -n nico-system \
    -o jsonpath='{.metadata.annotations.k8s\.v1\.cni\.cncf\.io/network-status}')
  if [ "$split_oob" = true ]; then
    printf '%s' "$relay_network_status" |
      jq -e --arg admin "$NICO_LOCAL_RELAY_ADMIN_IP" --arg bmc "$NICO_LOCAL_RELAY_BMC_IP" '
        any(.[]; .interface == "admin" and any(.ips[]?; . == $admin)) and
        any(.[]; .interface == "oob" and any(.ips[]?; . == $bmc))
      ' >/dev/null
  else
    printf '%s' "$relay_network_status" |
      jq -e --arg admin "$NICO_LOCAL_RELAY_ADMIN_IP" --arg bmc "$NICO_LOCAL_RELAY_BMC_IP" '
        any(.[]; .interface == "bmcadmin" and
          any(.ips[]?; . == $admin) and any(.ips[]?; . == $bmc))
      ' >/dev/null
  fi

  if [ "$split_oob" = true ]; then
    echo "NICo discovery is active on the separate admin, OOB underlay, and fabric networks"
  else
    echo "NICo discovery is active on bmc-admin and fabric"
  fi
  exit 0
fi

if [ "$mode" = image ] || [ ! -f "$IMAGE_ATTACHMENTS" ]; then
# The lab image captures these stateless deployments at zero replicas. Force
# away any residue before changing ConfigMaps or pod templates so Kubernetes
# cannot perform a rolling replacement while the cluster is still starting.
for deployment in nico-api nico-pxe nico-dhcp nico-bmc-proxy; do
  quiesce_deployment nico-system "$deployment"
done
quiesce_deployment nico-rest nico-rest-api

# These are top-level TOML keys. Insert them immediately before the first table
# in both compatibility copies rather than appending them inside a table.
kube get configmap nico-api-site-config-files -n nico-system -o json |
  jq --arg x86_pxe_boot_url "$X86_PXE_BOOT_URL" --arg arm_pxe_boot_url "$ARM_PXE_BOOT_URL" '
    def set_top_level($name; $value):
      if test("(?m)^" + $name + "[[:space:]]*=") then
        gsub("(?m)^" + $name + "[[:space:]]*=.*$"; $name + " = \"" + $value + "\"")
      else
        sub("(?m)^\\["; $name + " = \"" + $value + "\"\n\n[")
      end;
    def set_top_level_bool($name; $value):
      if test("(?m)^" + $name + "[[:space:]]*=") then
        gsub("(?m)^" + $name + "[[:space:]]*=.*$"; $name + " = " + ($value | tostring))
      else
        sub("(?m)^\\["; $name + " = " + ($value | tostring) + "\n\n[")
      end;
    .data |= with_entries(
      if (.key | endswith("site-config.toml")) then
        .value |= (
          set_top_level("x86_pxe_boot_url_override"; $x86_pxe_boot_url) |
          set_top_level("arm_pxe_boot_url_override"; $arm_pxe_boot_url) |
          set_top_level("initial_dpu_agent_upgrade_policy"; "off") |
          set_top_level_bool("tpm_required"; false)
        )
      else . end
    )
  ' | kube apply -f - >/dev/null

kube apply --server-side --field-manager=nico-local --force-conflicts \
  -f "$example_dir/k8s/networks.yaml"
for service in nico-pxe-external nico-pxe-external-80; do
  kube annotate service "$service" -n nico-system \
    metallb.universe.tf/loadBalancerIPs="$NICO_SITE_PXE_VIP" --overwrite >/dev/null
  if [ "$provisioning_mode" = dpf ]; then
    # DPF hosts reach the VIP through the ToR's routed service gateway.
    kube patch service "$service" -n nico-system --type merge \
      -p '{"spec":{"type":"LoadBalancer","externalTrafficPolicy":"Local"}}' >/dev/null
  else
    # Retain the separate PXE example's direct bridge attachment.
    kube patch service "$service" -n nico-system --type merge \
      -p '{"spec":{"type":"ClusterIP"}}' >/dev/null
  fi
done

pxe_image=$(kube get deployment nico-pxe -n nico-system \
  -o jsonpath='{.spec.template.spec.containers[?(@.name=="nico-pxe")].image}')
[ -n "$pxe_image" ] || {
  echo "nico-pxe deployment is missing its application image" >&2
  exit 1
}
pxe_patch=$(jq -c --arg image "$PXE_ARTIFACT_IMAGE" --arg pxe_image "$pxe_image" \
  --arg host_arch "$NICO_LOCAL_HOST_ARCH" \
  '.spec.template.spec.initContainers[0].image = $image |
   (.spec.template.spec.initContainers[] | select(.name == "nico-local-pxe-artifacts") | .env[]? | select(.name == "NICO_LOCAL_HOST_ARCH") | .value) = $host_arch |
   (.spec.template.spec.containers[] | select(.name == "nico-local-tftp") | .image) = $image |
   (.spec.template.spec.containers[] | select(.name == "nico-local-pxe-http-80") | .image) = $pxe_image' \
  "$example_dir/k8s/pxe-patch.json")
kube patch deployment nico-pxe -n nico-system --type strategic -p "$pxe_patch" >/dev/null
# The exact NICo iPXE NBP carries its own embedded boot script. Remove the old
# example-owned autoexec injection when upgrading an already attached cluster.
kube patch deployment nico-pxe -n nico-system --type strategic -p '
  {"spec":{"template":{"spec":{
    "containers":[{"name":"nico-local-tftp","volumeMounts":[
      {"mountPath":"/aarch64/autoexec.ipxe","$patch":"delete"}
    ]}],
    "volumes":[{"name":"nico-local-pxe-autoexec","$patch":"delete"}]
  }}}}
' >/dev/null
kube delete configmap/nico-local-pxe-autoexec -n nico-system \
  --ignore-not-found >/dev/null

existing_static_pxe_url=$(kube get configmap nico-pxe-env-config -n nico-system \
  -o jsonpath='{.data.CARBIDE_STATIC_PXE_URL}' 2>/dev/null || true)
if [ -n "$existing_static_pxe_url" ] && \
   [ "$existing_static_pxe_url" != "$STATIC_PXE_URL" ] && \
   [ "$existing_static_pxe_url" != "$LEGACY_STATIC_PXE_URL" ]; then
  echo "nico-pxe-env-config already has a different CARBIDE_STATIC_PXE_URL: $existing_static_pxe_url" >&2
  exit 1
fi
kube get configmap nico-pxe-env-config -n nico-system -o json |
  jq --arg url "$STATIC_PXE_URL" '.data.CARBIDE_STATIC_PXE_URL = $url' |
  kube apply -f - >/dev/null

dhcp_image=$(kube get deployment nico-dhcp -n nico-system -o jsonpath='{.spec.template.spec.containers[0].image}')
NICO_DHCP_IMAGE=$dhcp_image
export NICO_DHCP_IMAGE

update_attachment() {
  deployment=$1
  attachment=$2
  patch=$(jq -nc --arg attachment "$attachment" '{spec:{strategy:{type:"Recreate",rollingUpdate:null},template:{metadata:{annotations:{"k8s.v1.cni.cncf.io/networks":$attachment}}}}}')
  kube patch deployment "$deployment" -n nico-system --type merge -p "$patch" >/dev/null
}

if [ "$split_oob" = true ]; then
  dhcp_networks=$(jq -nc \
    --arg admin "$NICO_LOCAL_DHCP_ADMIN_ADDRESS" \
    --arg bmc "$NICO_LOCAL_DHCP_BMC_ADDRESS" \
    '[{name:"vm-admin",interface:"admin",ips:[$admin]},
      {name:"vm-oob",interface:"oob",ips:[$bmc]}]')
  proxy_networks=$(jq -nc \
    --arg bmc "$NICO_LOCAL_BMC_PROXY_BMC_ADDRESS" \
    '[{name:"vm-oob",interface:"oob",ips:[$bmc]}]')
  pxe_networks=$(jq -nc \
    --arg admin_tftp "$NICO_LOCAL_PXE_ADMIN_TFTP_ADDRESS" \
    --arg admin_http "$NICO_LOCAL_PXE_ADMIN_HTTP_ADDRESS" \
    --arg bmc_tftp "$NICO_LOCAL_PXE_BMC_TFTP_ADDRESS" \
    --arg bmc_http "$NICO_LOCAL_PXE_BMC_HTTP_ADDRESS" \
    '[{name:"vm-admin",interface:"admin",ips:[$admin_tftp,$admin_http]},
      {name:"vm-oob",interface:"oob",ips:[$bmc_tftp,$bmc_http]}]')
  api_networks=$(jq -nc \
    --arg fabric "$NICO_LOCAL_API_FABRIC_ADDRESS" \
    --arg admin "$NICO_LOCAL_API_ADMIN_ADDRESS" \
    --arg bmc "$NICO_LOCAL_API_BMC_ADDRESS" \
    '[{name:"vm-fabric",interface:"fabric",ips:[$fabric]},
      {name:"vm-admin",interface:"admin",ips:[$admin]},
      {name:"vm-oob",interface:"oob",ips:[$bmc]}]')
  dhcp_interfaces='["eth0", "admin", "oob"]'
  NICO_LOCAL_RELAY_NETWORKS=$(jq -c \
    --arg admin "$NICO_LOCAL_RELAY_ADMIN_ADDRESS" \
    --arg bmc "$NICO_LOCAL_RELAY_BMC_ADDRESS" \
    -n '[{name:"vm-admin",interface:"admin",ips:[$admin]},
         {name:"vm-oob",interface:"oob",ips:[$bmc]}]')
  NICO_LOCAL_RELAY_CLIENT_INTERFACES=admin,oob
else
  : "${NICO_LOCAL_BMC_PROXY_ADMIN_ADDRESS:?NICO_LOCAL_BMC_PROXY_ADMIN_ADDRESS is required without a separate OOB network}"
  : "${NICO_LOCAL_REGISTRY_LISTEN_IP:?NICO_LOCAL_REGISTRY_LISTEN_IP is required without a separate OOB network}"
  : "${NICO_LOCAL_REGISTRY_UPSTREAM_IP:?NICO_LOCAL_REGISTRY_UPSTREAM_IP is required without a separate OOB network}"
  dhcp_networks=$(jq -nc \
    --arg admin "$NICO_LOCAL_DHCP_ADMIN_ADDRESS" \
    --arg bmc "$NICO_LOCAL_DHCP_BMC_ADDRESS" \
    '[{name:"vm-bmc-admin",interface:"bmcadmin",ips:[$admin,$bmc]}]')
  proxy_networks=$(jq -nc \
    --arg admin "$NICO_LOCAL_BMC_PROXY_ADMIN_ADDRESS" \
    --arg bmc "$NICO_LOCAL_BMC_PROXY_BMC_ADDRESS" \
    '[{name:"vm-bmc-admin",interface:"bmcadmin",ips:[$admin,$bmc]}]')
  pxe_networks=$(jq -nc \
    --arg admin_tftp "$NICO_LOCAL_PXE_ADMIN_TFTP_ADDRESS" \
    --arg admin_http "$NICO_LOCAL_PXE_ADMIN_HTTP_ADDRESS" \
    --arg bmc_tftp "$NICO_LOCAL_PXE_BMC_TFTP_ADDRESS" \
    --arg bmc_http "$NICO_LOCAL_PXE_BMC_HTTP_ADDRESS" \
    '[{name:"vm-bmc-admin",interface:"bmcadmin",ips:[$admin_tftp,$admin_http,$bmc_tftp,$bmc_http]}]')
  api_networks=$(jq -nc \
    --arg fabric "$NICO_LOCAL_API_FABRIC_ADDRESS" \
    --arg admin "$NICO_LOCAL_API_ADMIN_ADDRESS" \
    --arg bmc "$NICO_LOCAL_API_BMC_ADDRESS" \
    '[{name:"vm-fabric",interface:"fabric",ips:[$fabric]},
      {name:"vm-bmc-admin",interface:"bmcadmin",ips:[$admin,$bmc]}]')
  dhcp_interfaces='["eth0", "bmcadmin"]'
  NICO_LOCAL_RELAY_NETWORKS=$(jq -c \
    --arg admin "$NICO_LOCAL_RELAY_ADMIN_ADDRESS" \
    --arg bmc "$NICO_LOCAL_RELAY_BMC_ADDRESS" \
    -n '[{name:"vm-bmc-admin",interface:"bmcadmin",ips:[$admin,$bmc]}]')
  NICO_LOCAL_RELAY_CLIENT_INTERFACES=bmcadmin
fi
NICO_LOCAL_REGISTRY_LISTEN_IP=${NICO_LOCAL_REGISTRY_LISTEN_IP:-}
NICO_LOCAL_REGISTRY_UPSTREAM_IP=${NICO_LOCAL_REGISTRY_UPSTREAM_IP:-}
export NICO_LOCAL_RELAY_NETWORKS NICO_LOCAL_RELAY_CLIENT_INTERFACES
"$RENDER_TEMPLATE" "$example_dir/k8s/dhcp-relay.yaml" | kube apply -f -
quiesce_deployment nico-system nico-local-dhcp-relay

kube get configmap nico-dhcp-config -n nico-system -o json |
  jq --argjson interfaces "$dhcp_interfaces" \
    '.data["kea_config.json"] |= (fromjson | .Dhcp4["interfaces-config"].interfaces = $interfaces | tojson)' |
  kube apply -f - >/dev/null
update_attachment nico-dhcp "$dhcp_networks"
update_attachment nico-bmc-proxy "$proxy_networks"
if [ "$provisioning_mode" = dpf ]; then
  [ "$split_oob" = true ] || {
    echo 'routed DPF PXE requires a separate OOB attachment' >&2
    exit 1
  }
  pxe_networks=$(printf '%s' "$pxe_networks" | jq -c '[.[] | select(.name != "vm-admin")]')
  api_networks=$(printf '%s' "$api_networks" | jq -c '[.[] | select(.name != "vm-admin")]')
fi
update_attachment nico-pxe "$pxe_networks"
update_attachment nico-api "$api_networks"

if [ "$mode" = image ]; then
  install -d -m 0755 "$(dirname -- "$IMAGE_ATTACHMENTS")"
  : >"$IMAGE_ATTACHMENTS"
  echo "NICo pod attachments and provisioning configuration captured; applications remain stopped"
  exit 0
fi
fi

# Start API and REST only after their runtime network attachments are final.
kube scale deployment/nico-api -n nico-system --replicas=1 >/dev/null
kube rollout status deployment/nico-api -n nico-system --timeout=8m
kube rollout status deployment/keycloak -n nico-rest --timeout=8m
kube scale deployment/nico-rest-api -n nico-rest --replicas=1 >/dev/null
kube rollout status deployment/nico-rest-api -n nico-rest --timeout=8m

api_pod=$(ready_pod nico-api)
kube get pod "$api_pod" -n nico-system -o jsonpath='{.metadata.annotations.k8s\.v1\.cni\.cncf\.io/network-status}' |
  jq -e 'length >= 2' >/dev/null

install -d -m 0755 "$(dirname -- "$PREPARED_MARKER")"
: >"$PREPARED_MARKER"
echo "NICo API and REST are ready for public enrollment"
