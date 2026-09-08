#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

cloud-init status --wait
/snap/bin/microk8s status --wait-ready
/usr/local/libexec/vm-nico-wait-registry
/snap/bin/microk8s kubectl rollout status \
  deployment/nico-api -n nico-system --timeout=15m
# Keycloak 24 otherwise derives its frontend issuer from each request Host.
# Pin it to the stable service URL that NICo REST registers so tokens obtained
# through a host-published port retain the same portable issuer.
/snap/bin/microk8s kubectl set env deployment/keycloak -n nico-rest \
  KC_HOSTNAME_URL=http://keycloak.nico-rest:8082 >/dev/null
# The REST process registers its Keycloak issuer only during startup. A cloned
# control plane starts both deployments concurrently, and /readyz does not
# prove that the issuer was registered. Wait for Keycloak, then replace the
# REST pod so its initial JWKS fetch cannot race identity-service readiness.
/snap/bin/microk8s kubectl rollout status \
  deployment/keycloak -n nico-rest --timeout=15m
/snap/bin/microk8s kubectl delete pod -n nico-rest \
  -l 'app=nico-rest-api,app.kubernetes.io/name=nico-rest-api,app.kubernetes.io/component=api' \
  --wait=true >/dev/null
/snap/bin/microk8s kubectl rollout status \
  deployment/nico-rest-api -n nico-rest --timeout=15m
/usr/local/libexec/nico-local-check-published-services

/usr/local/libexec/nico-local-build-pxe-artifacts
if [ -s /tmp/nico-local-dpu-image.vmi ]; then
  publish_arguments=(/tmp/nico-local-dpu-image.vmi)
  if [ -s /tmp/nico-local-host-image.vmi ]; then
    publish_arguments+=(/tmp/nico-local-host-image.vmi)
  fi
  provisioning_mode=
  IFS= read -r provisioning_mode </usr/share/nico/provisioning-mode
  if [ "$provisioning_mode" = dpf ]; then
    NICO_LOCAL_DPU_IMAGE_AS_BFB=true \
      /usr/local/libexec/nico-local-publish-dpu-image "${publish_arguments[@]}"
  else
    /usr/local/libexec/nico-local-publish-dpu-image "${publish_arguments[@]}"
  fi
fi
NICO_LOCAL_KUBECTL_BIN=/snap/microk8s/current/kubectl \
NICO_LOCAL_KUBECONFIG=/var/snap/microk8s/current/credentials/client.config \
  /usr/local/libexec/nico-local-configure-dpf-bfb
# NICo reads [dpf] only at process startup. Replace the single API pod so the
# final image captures the BFB and DPUDeployment selected from the built DPU
# artifact. Deleting the existing pod avoids a second 8 GiB rolling-surge pod.
/snap/bin/microk8s kubectl delete pod -n nico-system \
  -l 'app.kubernetes.io/component=api,app.kubernetes.io/name=nico-api,pod-template-hash' \
  --wait=true >/dev/null
if ! /snap/bin/microk8s kubectl rollout status \
  deployment/nico-api -n nico-system --timeout=15m; then
  echo 'nico-api did not become ready after applying the built DPU image; collecting cluster diagnostics' >&2
  /snap/bin/microk8s kubectl get deployment/nico-api -n nico-system -o wide >&2
  /snap/bin/microk8s kubectl get replicasets,pods -n nico-system \
    -l 'app.kubernetes.io/component=api,app.kubernetes.io/name=nico-api' \
    -o wide >&2
  /snap/bin/microk8s kubectl describe pods -n nico-system \
    -l 'app.kubernetes.io/component=api,app.kubernetes.io/name=nico-api' >&2
  /snap/bin/microk8s kubectl get events -n nico-system \
    --sort-by=.lastTimestamp >&2
  /snap/bin/microk8s kubectl logs deployment/nico-api -n nico-system \
    --all-containers=true --tail=300 >&2
  exit 1
fi
# Do not capture a merely healthy API with stale DPF objects. Wait for NICo's
# startup reconciliation and the real DPF BFB controller to accept the local
# artifact while its PXE service is still available.
dpu_top_hash=$(cat /usr/share/nico-local/install-images/dpu/top-hash)
dpu_top_digest=${dpu_top_hash#sha256:}
dpu_image_url=http://nico-pxe-external.nico-system.svc.cluster.local:8080/public/blobs/internal/dpu-image/layers/$dpu_top_digest/disk.qcow2
dpu_bfb_name=bf-bundle-$(printf '%s' "$dpu_image_url" | sha256sum | awk '{print $1}')
dpu_bfb_found=false
for _attempt in $(seq 1 180); do
  if /snap/bin/microk8s kubectl get bfb "$dpu_bfb_name" \
    -n dpf-operator-system >/dev/null 2>&1; then
    dpu_bfb_found=true
    break
  fi
  sleep 2
done
if [[ "$dpu_bfb_found" != true ]]; then
  echo "NICo did not create the BFB selected from the built DPU image" >&2
  exit 1
fi
/snap/bin/microk8s kubectl wait bfb/"$dpu_bfb_name" \
  -n dpf-operator-system --for=condition=Ready --timeout=15m
dpu_deployment_selected=false
for _attempt in $(seq 1 180); do
  if /snap/bin/microk8s kubectl get dpudeployments \
    -n dpf-operator-system -o json | jq -e --arg bfb "$dpu_bfb_name" \
      'any(.items[]; .spec.dpus.bfb == $bfb)' >/dev/null; then
    dpu_deployment_selected=true
    break
  fi
  sleep 2
done
if [[ "$dpu_deployment_selected" != true ]]; then
  echo "NICo did not select the built DPU image in a DPUDeployment" >&2
  exit 1
fi
NICO_LOCAL_KUBECTL_BIN=/snap/microk8s/current/kubectl \
NICO_LOCAL_KUBECONFIG=/var/snap/microk8s/current/credentials/client.config \
  /usr/local/libexec/nico-local-configure-host-os

# Capture the runtime-attached applications at zero replicas. The lab's first
# boot prepares their Multus configuration, starts API and REST, completes the
# runtime DPF setup, and then activates discovery before owner enrollment.
quiesce_deployment() {
  namespace=$1
  deployment=$2
  /snap/bin/microk8s kubectl scale deployment/"$deployment" \
    -n "$namespace" --replicas=0 >/dev/null
  /snap/bin/microk8s kubectl delete pod -n "$namespace" \
    -l "app.kubernetes.io/name=$deployment" \
    --ignore-not-found --grace-period=0 --force --wait=true >/dev/null
}
for deployment in nico-api nico-pxe nico-dhcp nico-bmc-proxy; do
  quiesce_deployment nico-system "$deployment"
done
quiesce_deployment nico-rest nico-rest-api

docker system prune --all --force --volumes
rm -rf /var/cache/nico-local-mkosi
sync
fstrim --all --verbose

# Booting this child during construction consumes the control-plane image's staged
# certificate refresh. Restage it so the first real lab boot refreshes against
# the cloud-init-configured admin and fabric topology.
/usr/local/libexec/vm-nico-prepare-certificate-refresh

rm -f /tmp/nico-local-dpu-image.vmi /tmp/nico-local-host-image.vmi

cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
