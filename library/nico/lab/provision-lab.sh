#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

kubectl=${NICO_LOCAL_KUBECTL_BIN:-/snap/microk8s/current/kubectl}
kubeconfig=${NICO_LOCAL_KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
assets=${NICO_LOCAL_ASSETS:-/usr/share/nico-local}
provisioned_marker=${NICO_LOCAL_PROVISIONED_MARKER:-/var/lib/vm/nico-local-provisioned}
provisioning_mode_file=${NICO_LOCAL_PROVISIONING_MODE_FILE:-/usr/share/nico/provisioning-mode}
systemctl_command=${NICO_LOCAL_SYSTEMCTL_COMMAND:-systemctl}

if [[ -f "$provisioned_marker" ]]; then
  printf 'NICo-local cluster was already enrolled.\n'
  exit 0
fi

provisioning_mode=$(cat "$provisioning_mode_file")
case "$provisioning_mode" in
  dpf|pxe) ;;
  *) echo "NICo image provisioning mode must be dpf or pxe" >&2; exit 1 ;;
esac

if [[ "$provisioning_mode" == dpf ]]; then
  "$systemctl_command" enable --now \
    nico-local-dpf-compatibility.service \
    nico-local-dpf-registry-proxy.service \
    nico-local-dpf-redfish-proxy@1.service \
    nico-local-dpf-redfish-proxy@2.service \
    nico-local-dpf-redfish-proxy@3.service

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

  for _attempt in {1..60}; do
    if curl --fail --silent --show-error --insecure \
        "https://$dpf_helm_host:32443/v2/" >/dev/null; then
      break
    fi
    if [[ "$_attempt" -eq 60 ]]; then
      echo "NICo local DPF chart TLS proxy did not become ready" >&2
      exit 1
    fi
    sleep 1
  done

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

else
  KUBECTL_BIN=$kubectl \
  KUBECONFIG=$kubeconfig \
  NICO_LOCAL_PXE_ARTIFACT_IMAGE=localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts \
    "$assets/attach-nico.sh"
fi

KUBECTL_BIN=$kubectl \
KUBECONFIG=$kubeconfig \
NICO_LOCAL_PROVISIONING_MODE_FILE="$provisioning_mode_file" \
  "$assets/publish-site-root.sh"

# Attachment rollouts can put enough load on the single-node control plane for
# Vault's liveness probe to restart its container. Ensure that restart is
# unsealed before credential seeding talks to Vault directly.
"$systemctl_command" restart vm-nico-vault-unseal.service

KUBECTL_BIN=$kubectl \
KUBECONFIG=$kubeconfig \
NICO_LOCAL_REGISTRY_ENDPOINT=localhost:32000 \
  "$assets/seed-credentials.sh"

if [[ "$provisioning_mode" == dpf ]]; then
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
  dpu_clusters=$(
    "$kubectl" --kubeconfig "$kubeconfig" get dpuclusters \
      -n dpf-operator-system -o json
  )
  [[ $(printf '%s' "$dpu_clusters" | jq '.items | length') -eq 1 ]] || {
    echo "expected exactly one DPUCluster" >&2
    exit 1
  }
  dpu_cluster=$(printf '%s' "$dpu_clusters" | jq -r '.items[0].metadata.name')
  dpu_cluster_vip=${NICO_DPF_DPU_CLUSTER_VIP:?NICO_DPF_DPU_CLUSTER_VIP is required for the DPF NICo image}
  dpu_interface=${NICO_DPF_DPU_INTERFACE:?NICO_DPF_DPU_INTERFACE is required for the DPF NICo image}
  case "$dpu_cluster_vip" in
    *[!0-9A-Fa-f:.]*|'')
      echo "NICO_DPF_DPU_CLUSTER_VIP is not an IP address: $dpu_cluster_vip" >&2
      exit 1
      ;;
  esac
  case "$dpu_interface" in
    *[!A-Za-z0-9_.:-]*|'')
      echo "NICO_DPF_DPU_INTERFACE is not a network interface name: $dpu_interface" >&2
      exit 1
      ;;
  esac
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
  dpu_cluster_patch=$(jq -nc \
    --arg interface "$dpu_interface" \
    --arg vip "$dpu_cluster_vip" \
    '{spec:{clusterEndpoint:{keepalived:{interface:$interface,vip:$vip}}}}')
  "$kubectl" --kubeconfig "$kubeconfig" patch dpucluster \
    "$dpu_cluster" -n dpf-operator-system --type=merge \
    -p "$dpu_cluster_patch" >/dev/null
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
    echo "DPF provisioning controller did not accept the runtime API and BFB registry addresses" >&2
    exit 1
  fi
  "$kubectl" --kubeconfig "$kubeconfig" rollout status deployment \
    dpf-provisioning-controller-manager -n dpf-operator-system \
    --timeout=5m >/dev/null
  keepalived_daemonset="$dpu_cluster-keepalived"
  for _attempt in {1..300}; do
    if keepalived=$(
        "$kubectl" --kubeconfig "$kubeconfig" get daemonset \
          "$keepalived_daemonset" -n dpf-operator-system -o json \
          2>/dev/null
      ) && printf '%s' "$keepalived" | jq -e \
        --arg interface "$dpu_interface" \
        --arg vip "$dpu_cluster_vip" \
        'any(.spec.template.spec.initContainers[]?.env[]?;
           .name == "INTERFACE" and .value == $interface) and
         any(.spec.template.spec.initContainers[]?.env[]?;
           .name == "VIRTUAL_IP" and .value == $vip)' \
        >/dev/null; then
      break
    fi
    sleep 1
  done
  if ! printf '%s' "${keepalived:-}" | jq -e \
      --arg interface "$dpu_interface" \
      --arg vip "$dpu_cluster_vip" \
      'any(.spec.template.spec.initContainers[]?.env[]?;
         .name == "INTERFACE" and .value == $interface) and
       any(.spec.template.spec.initContainers[]?.env[]?;
         .name == "VIRTUAL_IP" and .value == $vip)' \
      >/dev/null; then
    echo "DPF keepalived did not accept the runtime DPU cluster endpoint" >&2
    exit 1
  fi
  "$kubectl" --kubeconfig "$kubeconfig" rollout status daemonset \
    "$keepalived_daemonset" -n dpf-operator-system --timeout=5m >/dev/null

  # First boot starts NICo API and triggers its one-shot DPF catalog
  # reconciliation. Apply the local TLS endpoint after that reconciliation so
  # it cannot restore the image's original plain-HTTP repository URL over this
  # compatibility patch.
  system_ca_bundle=/etc/ssl/certs/ca-certificates.crt
  registry_ca_certificate=/var/lib/nico-local/dpf-compatibility/registry.crt
  for certificate in "$system_ca_bundle" "$registry_ca_certificate"; do
    [[ -s "$certificate" ]] || {
      printf 'required DPF registry trust file is missing: %s\n' "$certificate" >&2
      exit 1
    }
  done
  registry_ca_bundle=$(mktemp)
  cleanup_registry_ca_bundle() {
    rm -f -- "$registry_ca_bundle"
  }
  cleanup_registry_ca_bundle_on_exit() {
    status=$?
    trap - EXIT HUP INT TERM
    if ! cleanup_registry_ca_bundle; then
      echo "failed to remove temporary DPF registry CA bundle" >&2
      exit 1
    fi
    exit "$status"
  }
  trap cleanup_registry_ca_bundle_on_exit EXIT HUP INT TERM
  cat "$system_ca_bundle" "$registry_ca_certificate" >"$registry_ca_bundle"
  "$kubectl" --kubeconfig "$kubeconfig" create configmap \
      nico-local-dpf-registry-ca -n dpf-operator-system \
      --from-file="ca-certificates.crt=$registry_ca_bundle" \
      --dry-run=client -o yaml |
    "$kubectl" --kubeconfig "$kubeconfig" apply -f - >/dev/null
  registry_ca_digest=$(sha256sum "$registry_ca_bundle" | awk '{print $1}')
  controller_patch=$(jq -nc --arg digest "$registry_ca_digest" '
    {
      spec: {
        template: {
          metadata: {
            annotations: {
              "nico-local.nvidia.com/registry-ca-sha256": $digest
            }
          },
          spec: {
            containers: [{
              name: "manager",
              env: [{
                name: "SSL_CERT_FILE",
                value: "/etc/nico-local/ca-certificates.crt"
              }],
              volumeMounts: [{
                name: "nico-local-registry-ca",
                mountPath: "/etc/nico-local/ca-certificates.crt",
                subPath: "ca-certificates.crt",
                readOnly: true
              }]
            }],
            volumes: [{
              name: "nico-local-registry-ca",
              configMap: {name: "nico-local-dpf-registry-ca"}
            }]
          }
        }
      }
    }
  ')
  "$kubectl" --kubeconfig "$kubeconfig" patch deployment \
    dpuservice-controller-manager -n dpf-operator-system \
    --type=strategic -p "$controller_patch" >/dev/null
  "$kubectl" --kubeconfig "$kubeconfig" rollout status deployment \
    dpuservice-controller-manager -n dpf-operator-system --timeout=5m >/dev/null
  if ! cleanup_registry_ca_bundle; then
    echo "failed to remove temporary DPF registry CA bundle" >&2
    exit 1
  fi
  trap - EXIT HUP INT TERM

  templates=$(
    "$kubectl" --kubeconfig "$kubeconfig" get dpuservicetemplates \
      -n dpf-operator-system -o json
  )
  while IFS= read -r template; do
    [[ -n "$template" ]] || continue
    patch=$(jq -nc --arg repository "oci://$dpf_helm_tls_repository" \
      '{spec:{helmChart:{source:{repoURL:$repository}}}}')
    "$kubectl" --kubeconfig "$kubeconfig" patch dpuservicetemplate "$template" \
      -n dpf-operator-system --type=merge -p "$patch" >/dev/null
  done < <(
    printf '%s' "$templates" | jq -r --arg repository "oci://$dpf_helm_repository" \
      '.items[] | select(.spec.helmChart.source.repoURL == $repository) | .metadata.name'
  )

  # Expected Machines and the runtime DPF endpoints must exist before NICo's
  # discovery-facing services can create provisioning work for those hosts.
  KUBECTL_BIN=$kubectl \
  KUBECONFIG=$kubeconfig \
  NICO_LOCAL_PXE_ARTIFACT_IMAGE=localhost:32000/nico/nvmetal-carbide:nico-local-pxe-static \
    "$assets/attach-nico.sh"

  completion_message='NICo-local cluster attachments, DPF chart repository, credentials, and site root are ready.'
else
  completion_message='NICo-local cluster attachments, credentials, and site root are ready.'
fi

install -d -m 0755 "$(dirname -- "$provisioned_marker")"
: >"$provisioned_marker"
printf '%s\n' "$completion_message"
