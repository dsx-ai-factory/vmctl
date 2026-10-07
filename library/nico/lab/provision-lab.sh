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
  host_count=${NICO_LOCAL_HOST_COUNT:-2}
  case "$host_count" in
    [2-8]) ;;
    *) echo 'NICO_LOCAL_HOST_COUNT must be an integer from 2 through 8' >&2; exit 2 ;;
  esac
  "$systemctl_command" enable --now \
    nico-local-dpf-compatibility.service \
    nico-local-dpf-registry-proxy.service
  for number in $(seq 1 "$host_count"); do
    "$systemctl_command" enable --now "nico-local-dpf-redfish-proxy@$number.service"
  done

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


else
  KUBECTL_BIN=$kubectl \
  KUBECONFIG=$kubeconfig \
  NICO_LOCAL_PXE_ARTIFACT_IMAGE=localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts \
    "$assets/attach-nico.sh"
fi

if [[ "$provisioning_mode" == dpf ]]; then
  KUBECTL_BIN=$kubectl \
  KUBECONFIG=$kubeconfig \
  NICO_LOCAL_PROVISIONING_MODE_FILE="$provisioning_mode_file" \
    "$assets/publish-site-root.sh" --dpf-only
else
  KUBECTL_BIN=$kubectl \
  KUBECONFIG=$kubeconfig \
  NICO_LOCAL_PROVISIONING_MODE_FILE="$provisioning_mode_file" \
    "$assets/publish-site-root.sh"
fi

# Attachment rollouts can put enough load on the single-node control plane for
# Vault's liveness probe to restart its container. Ensure that restart is
# unsealed before credential seeding talks to Vault directly.
"$systemctl_command" restart vm-nico-vault-unseal.service

KUBECTL_BIN=$kubectl \
KUBECONFIG=$kubeconfig \
NICO_LOCAL_REGISTRY_ENDPOINT=localhost:32000 \
NICO_LOCAL_MOCK_DPU_COUNT=${host_count:-0} \
  "$assets/seed-credentials.sh"

if [[ "$provisioning_mode" == dpf ]]; then
  if [[ ! -f "${NICO_LOCAL_IMAGE_ATTACHMENTS_FILE:-/usr/share/nico-local/image-attachments-ready}" ]]; then
    bash "${NICO_LOCAL_CONFIGURE_DPF_ENDPOINTS_COMMAND:-/usr/local/libexec/nico-local-configure-dpf-endpoints}"
  fi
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

  # Runtime DPF endpoints and the complete immutable PXE payload must exist
  # before discovery starts. Expected Machines are registered later through
  # the public owner interface while these discovery services are active.
  KUBECTL_BIN=$kubectl \
  KUBECONFIG=$kubeconfig \
  NICO_LOCAL_PXE_ARTIFACT_IMAGE=localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts \
    "$assets/attach-nico.sh"

  KUBECTL_BIN=$kubectl \
  KUBECONFIG=$kubeconfig \
  NICO_LOCAL_PROVISIONING_MODE_FILE="$provisioning_mode_file" \
    "$assets/publish-site-root.sh" --pxe-only

  completion_message='NICo-local cluster attachments, DPF chart repository, credentials, and site root are ready.'
else
  completion_message='NICo-local cluster attachments, credentials, and site root are ready.'
fi

install -d -m 0755 "$(dirname -- "$provisioned_marker")"
: >"$provisioned_marker"
printf '%s\n' "$completion_message"
