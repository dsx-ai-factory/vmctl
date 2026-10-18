#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Fixed DPF endpoints and chart configuration; no guest links or fresh identity.
set -euo pipefail
kubectl=${NICO_LOCAL_KUBECTL_BIN:-/snap/microk8s/current/kubectl}
kubeconfig=${NICO_LOCAL_KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
assets=${NICO_LOCAL_ASSETS:-/usr/share/nico-local}
dpf_helm_repository=${NICO_DPF_HELM_REPOSITORY:?NICO_DPF_HELM_REPOSITORY is required for the DPF NICo image}
case "$dpf_helm_repository" in
  oci://*) ;;
  *) echo "NICO_DPF_HELM_REPOSITORY must begin with oci://" >&2; exit 1 ;;
esac
dpf_helm_repository=${dpf_helm_repository#oci://}
case "$dpf_helm_repository" in
  ''|/*|*/|*//*|*[!A-Za-z0-9./:-]*)
    echo "invalid NICO_DPF_HELM_REPOSITORY" >&2
    exit 1
    ;;
  */*) ;;
  *) echo "NICO_DPF_HELM_REPOSITORY must include a repository path" >&2; exit 1 ;;
esac
dpf_helm_registry=${dpf_helm_repository%%/*}
dpf_helm_path=${dpf_helm_repository#*/}
case "$dpf_helm_registry" in
  *:*) dpf_helm_host=${dpf_helm_registry%:*} ;;
  *) dpf_helm_host=$dpf_helm_registry ;;
esac
dpf_helm_tls_repository=$dpf_helm_host:32443/$dpf_helm_path

cat <<EOF | "$kubectl" --kubeconfig "$kubeconfig" apply -f - >/dev/null
apiVersion: v1
kind: Secret
metadata:
  name: nico-local-oci-helm
  namespace: dpf-operator-system
  labels:
    argocd.argoproj.io/secret-type: repository
stringData:
  name: nico-local
  url: $dpf_helm_tls_repository
  type: helm
  enableOCI: "true"
  insecure: "true"
EOF

# DPF owns its bfb-registry Service through the elected provisioning pod.
# Replacing that pod can garbage-collect and recreate the Service with a new
# allocated NodePort. Keep the address given back to DPF stable by selecting
# the same registry pod through an ownerless example-managed Service.
"$kubectl" --kubeconfig "$kubeconfig" apply \
  -f "$assets/k8s/dpf-bfb-registry-service.yaml" >/dev/null
bfb_registry_node_port=
for _attempt in {1..300}; do
  if bfb_registry_node_port=$(
      "$kubectl" --kubeconfig "$kubeconfig" get service \
        nico-local-dpf-bfb-registry \
        -n dpf-operator-system -o jsonpath='{.spec.ports[0].nodePort}' \
        2>/dev/null
    ) && [[ "$bfb_registry_node_port" =~ ^[0-9]+$ ]]; then
    break
  fi
  sleep 1
done
[[ "$bfb_registry_node_port" =~ ^[0-9]+$ ]] || {
  echo "stable DPF BFB registry NodePort did not become ready" >&2
  exit 1
}
operator_configs=$(
  "$kubectl" --kubeconfig "$kubeconfig" get dpfoperatorconfigs \
    -n dpf-operator-system -o json
)
[[ $(printf '%s' "$operator_configs" | jq '.items | length') -eq 1 ]] || {
  echo "expected exactly one DPFOperatorConfig" >&2
  exit 1
}
operator_config=$(printf '%s' "$operator_configs" | jq -r '.items[0].metadata.name')
dpf_api_vip=${NICO_DPF_K8S_API_VIP:?NICO_DPF_K8S_API_VIP is required for the DPF NICo image}
dpf_api_port=${NICO_DPF_K8S_API_PORT:?NICO_DPF_K8S_API_PORT is required for the DPF NICo image}
case "$dpf_api_vip" in
  *[!0-9A-Fa-f:.]*|'')
    echo "NICO_DPF_K8S_API_VIP is not an IP address: $dpf_api_vip" >&2
    exit 1
    ;;
esac
case "$dpf_api_port" in
  *[!0-9]*|'')
    echo "NICO_DPF_K8S_API_PORT must be an integer from 1 through 65535" >&2
    exit 1
    ;;
esac
if ((dpf_api_port < 1 || dpf_api_port > 65535)); then
  echo "NICO_DPF_K8S_API_PORT must be an integer from 1 through 65535" >&2
  exit 1
fi
# The DPU receives an address in 192.168.50.0/24 before its agent starts.
# Advertise the compatibility address on that same link so first-boot
# cloud-init can install the agent package from the BFB registry.
bfb_registry_address="http://192.168.50.250:$bfb_registry_node_port"
operator_patch=$(jq -nc \
  --arg address "$bfb_registry_address" \
  --arg api_vip "$dpf_api_vip" \
  --argjson api_port "$dpf_api_port" \
  '{spec:{
    overrides:{
      kubernetesAPIServerVIP:$api_vip,
      kubernetesAPIServerPort:$api_port
    },
    provisioningController:{registry:{loadBalancerAddress:$address}}
  }}')
"$kubectl" --kubeconfig "$kubeconfig" patch dpfoperatorconfig \
  "$operator_config" -n dpf-operator-system --type=merge \
  -p "$operator_patch" >/dev/null
dms_api_endpoint="KUBERNETES_SERVICE_HOST=$dpf_api_vip,KUBERNETES_SERVICE_PORT=$dpf_api_port"
for _attempt in {1..300}; do
  if provisioning_deployment=$(
      "$kubectl" --kubeconfig "$kubeconfig" get deployment \
        dpf-provisioning-controller-manager -n dpf-operator-system -o json \
        2>/dev/null
    ) && printf '%s' "$provisioning_deployment" | jq -e \
      --arg registry_expected "--bfb-registry-load-balancer-address=$bfb_registry_address" \
      --arg dms_expected "--dms-pod-envs=$dms_api_endpoint" \
      'any(.spec.template.spec.containers[]?.args[]?; . == $registry_expected) and
       any(.spec.template.spec.containers[]?.args[]?; . == $dms_expected)' \
      >/dev/null; then
    break
  fi
  sleep 1
done
if ! printf '%s' "${provisioning_deployment:-}" | jq -e \
    --arg registry_expected "--bfb-registry-load-balancer-address=$bfb_registry_address" \
    --arg dms_expected "--dms-pod-envs=$dms_api_endpoint" \
    'any(.spec.template.spec.containers[]?.args[]?; . == $registry_expected) and
     any(.spec.template.spec.containers[]?.args[]?; . == $dms_expected)' \
    >/dev/null; then
  echo "DPF provisioning controller did not accept the configured API and BFB registry addresses" >&2
  exit 1
fi
"$kubectl" --kubeconfig "$kubeconfig" rollout status deployment \
  dpf-provisioning-controller-manager -n dpf-operator-system \
  --timeout=5m >/dev/null

# Flannel must advertise the shared OOB wire, not QEMU's per-VM NAT
# address. Set the native chart value while constructing the lab image;
# the runtime example also repairs this owner for retained older images.
"$kubectl" --kubeconfig "$kubeconfig" patch dpuservice flannel \
  -n dpf-operator-system --type=merge \
  -p '{"spec":{"helmChart":{"values":{"flannel":{"flannel":{"args":["--ip-masq","--kube-subnet-mgr","--iface=oob_net0"]}}}}}}' >/dev/null
