#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
KUBECTL_BIN=${KUBECTL_BIN:-/snap/microk8s/current/kubectl}
KUBECONFIG=${KUBECONFIG:-$HOME/.kube/config}
NICO_LOCAL_BMC_TAG=${NICO_LOCAL_BMC_TAG:-nico-local}
NICO_LOCAL_DPU_AGENT_TAG=${NICO_LOCAL_DPU_AGENT_TAG:-nico-local}
export NICO_LOCAL_BMC_TAG
export NICO_LOCAL_BMC_IMAGE=${NICO_LOCAL_BMC_IMAGE:-10.0.2.2:5000/nico/bmc-mock:$NICO_LOCAL_BMC_TAG}
export NICO_LOCAL_DPU_AGENT_IMAGE=${NICO_LOCAL_DPU_AGENT_IMAGE:-10.0.2.2:5000/nico/forge-dpu-agent:$NICO_LOCAL_DPU_AGENT_TAG}

[ "$#" -eq 1 ] || {
  echo "usage: $0 /path/to/infra-controller" >&2
  exit 2
}
infra_source=$(CDPATH= cd -- "$1" && pwd)

if ! curl -fsS \
  -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json' \
  "http://127.0.0.1:5000/v2/nico/bmc-mock/manifests/$NICO_LOCAL_BMC_TAG" >/dev/null 2>&1; then
  "$example_dir/build-bmc-mock.sh" "$infra_source"
fi

if ! curl -fsS \
  -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json' \
  "http://127.0.0.1:5000/v2/nico/forge-dpu-agent/manifests/$NICO_LOCAL_DPU_AGENT_TAG" >/dev/null 2>&1; then
  NICO_LOCAL_DPU_AGENT_BUILD_IMAGE="localhost:5000/nico/forge-dpu-agent:$NICO_LOCAL_DPU_AGENT_TAG" \
    "$example_dir/build-dpu-agent.sh"
fi

"$VM_BIN" --state-dir "$STATE_DIR" build -t nico-local/dpu-os \
  "$example_dir/../network-services/dpu"
"$VM_BIN" --state-dir "$STATE_DIR" stack build -f "$example_dir/vm.yaml"
"$example_dir/build-pxe-artifacts.sh" "$infra_source"
"$VM_BIN" --state-dir "$STATE_DIR" stack up -f "$example_dir/vm.yaml"
VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" "$example_dir/export-networks.sh"

if ! "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" get crd network-attachment-definitions.k8s.cni.cncf.io >/dev/null 2>&1; then
  sudo microk8s enable multus
fi
KUBECTL_BIN="$KUBECTL_BIN" KUBECONFIG="$KUBECONFIG" "$example_dir/attach-nico.sh"
VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" KUBECTL_BIN="$KUBECTL_BIN" KUBECONFIG="$KUBECONFIG" "$example_dir/verify.sh"
