#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
KUBECTL_BIN=${KUBECTL_BIN:-/snap/microk8s/current/kubectl}
KUBECONFIG=${KUBECONFIG:-$HOME/.kube/config}
NICO_LOCAL_BMC_TAG=${NICO_LOCAL_BMC_TAG:-nico-local}
NICO_LOCAL_DPU_AGENT_TAG=${NICO_LOCAL_DPU_AGENT_TAG:-nico-local}
NICO_LOCAL_DHCP_SERVER_TAG=${NICO_LOCAL_DHCP_SERVER_TAG:-nico-local}
NICO_HARDWARE_SHIM_SOURCE=${NICO_HARDWARE_SHIM_SOURCE:-$repo_root/../nico-hardware-shim}
export NICO_LOCAL_BMC_TAG
export NICO_LOCAL_BMC_IMAGE=${NICO_LOCAL_BMC_IMAGE:-10.0.2.2:5000/nico/bmc-mock:$NICO_LOCAL_BMC_TAG}
export NICO_LOCAL_DPU_AGENT_IMAGE=${NICO_LOCAL_DPU_AGENT_IMAGE:-10.0.2.2:5000/nico/forge-dpu-agent:$NICO_LOCAL_DPU_AGENT_TAG}
export NICO_LOCAL_DHCP_SERVER_IMAGE=${NICO_LOCAL_DHCP_SERVER_IMAGE:-10.0.2.2:5000/nico/forge-dhcp-server:$NICO_LOCAL_DHCP_SERVER_TAG}
export PKR_VAR_nico_bmc_image="$NICO_LOCAL_BMC_IMAGE"
export PKR_VAR_nico_dpu_agent_image="$NICO_LOCAL_DPU_AGENT_IMAGE"
export PKR_VAR_nico_dhcp_server_image="$NICO_LOCAL_DHCP_SERVER_IMAGE"

registry_has_architecture() {
  repository=$1
  tag=$2
  architecture=$3
  curl -fsS \
    -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json' \
    "http://127.0.0.1:5000/v2/$repository/manifests/$tag" 2>/dev/null |
    jq -e --arg architecture "$architecture" \
      'any(.manifests[]?; .platform.architecture == $architecture)' >/dev/null
}

[ "$#" -eq 1 ] || {
  echo "usage: $0 /path/to/infra-controller" >&2
  exit 2
}
infra_source=$(CDPATH= cd -- "$1" && pwd)

input_dir=${NICO_LOCAL_INPUT_DIR:-$STATE_DIR/nico-local-inputs}
install -d -m 0700 "$input_dir"

# The live site root is generated during NICo deployment. A source-tree
# development CA can have the same subject with a different key, allowing
# registration while breaking the agent's authenticated follow-up connection.
# Bake the exact public trust anchor used by the running site.
site_root="$input_dir/forge-root.pem"
site_root_tmp=$(mktemp "$input_dir/.forge-root.XXXXXX")
trap 'rm -f "$site_root_tmp"' EXIT HUP INT TERM
"$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" -n cert-manager get secret site-root \
  -o 'go-template={{index .data "tls.crt" | base64decode}}' >"$site_root_tmp"
openssl x509 -in "$site_root_tmp" -checkend 0 -noout
chmod 0600 "$site_root_tmp"
mv -f "$site_root_tmp" "$site_root"
trap - EXIT HUP INT TERM

"$example_dir/build-arm64-nico.sh" "$infra_source"

[ -f "$NICO_HARDWARE_SHIM_SOURCE/go.mod" ] || {
  echo "NICo hardware shim source is missing: $NICO_HARDWARE_SHIM_SOURCE" >&2
  echo "set NICO_HARDWARE_SHIM_SOURCE to the standalone Go product checkout" >&2
  exit 1
}
just --justfile "$NICO_HARDWARE_SHIM_SOURCE/Justfile" build-linux-amd64
just --justfile "$NICO_HARDWARE_SHIM_SOURCE/Justfile" build-linux-arm64
export PKR_VAR_nico_hardware_shim_binary="$NICO_HARDWARE_SHIM_SOURCE/build/linux-arm64/nico-hardware-shim"
export PKR_VAR_nico_hardware_shim_service="$NICO_HARDWARE_SHIM_SOURCE/packaging/systemd/nico-hardware-shim.service"
export PKR_VAR_nico_flint_binary="$NICO_HARDWARE_SHIM_SOURCE/build/linux-arm64/nico-flint"
export PKR_VAR_nico_forge_root_ca="$site_root"

# These host and BMC lab-integration adapters are intentionally not part of the
# HBN/flint hardware-shim product. Require their owner to provide explicit
# build inputs instead of silently reaching into the slimmed product checkout.
: "${PKR_VAR_nico_host_discovery_binary:?set PKR_VAR_nico_host_discovery_binary to the x86_64 host lifecycle adapter}"
: "${PKR_VAR_nico_host_discovery_service:?set PKR_VAR_nico_host_discovery_service to its systemd unit}"
: "${PKR_VAR_nico_redfish_overlay_binary:?set PKR_VAR_nico_redfish_overlay_binary to the x86_64 BMC power adapter}"
: "${PKR_VAR_nico_redfish_overlay_service:?set PKR_VAR_nico_redfish_overlay_service to its systemd unit}"

[ -f "$PKR_VAR_nico_forge_root_ca" ] || {
  echo "live NICo Forge root CA is missing: $PKR_VAR_nico_forge_root_ca" >&2
  exit 1
}

if ! curl -fsS \
  -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json' \
  "http://127.0.0.1:5000/v2/nico/bmc-mock/manifests/$NICO_LOCAL_BMC_TAG" >/dev/null 2>&1; then
  "$example_dir/build-bmc-mock.sh" "$infra_source"
fi

if ! registry_has_architecture nico/forge-dhcp-server "$NICO_LOCAL_DHCP_SERVER_TAG" arm64; then
  NICO_LOCAL_DHCP_SERVER_BUILD_IMAGE="localhost:5000/nico/forge-dhcp-server:$NICO_LOCAL_DHCP_SERVER_TAG" \
    "$example_dir/build-dhcp-server.sh" "$infra_source"
fi

if ! registry_has_architecture nico/forge-dpu-agent "$NICO_LOCAL_DPU_AGENT_TAG" arm64; then
  NICO_LOCAL_DPU_AGENT_BUILD_IMAGE="localhost:5000/nico/forge-dpu-agent:$NICO_LOCAL_DPU_AGENT_TAG" \
    "$example_dir/build-dpu-agent.sh" "$infra_source"
fi

VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" \
  "$example_dir/start-power-controller.sh"
"$VM_BIN" --state-dir "$STATE_DIR" build -t nico-local/dpu-os \
  "$example_dir/dpu"
"$VM_BIN" --state-dir "$STATE_DIR" stack build -f "$example_dir/vm.yaml"
"$example_dir/build-pxe-artifacts.sh" "$infra_source"
"$VM_BIN" --state-dir "$STATE_DIR" stack up -f "$example_dir/vm.yaml"
VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" "$example_dir/export-networks.sh"

if ! "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" get crd network-attachment-definitions.k8s.cni.cncf.io >/dev/null 2>&1; then
  sudo microk8s enable multus
fi
KUBECTL_BIN="$KUBECTL_BIN" KUBECONFIG="$KUBECONFIG" "$example_dir/attach-nico.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" KUBECTL_BIN="$KUBECTL_BIN" KUBECONFIG="$KUBECONFIG" "$example_dir/verify.sh"
