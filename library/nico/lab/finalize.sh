#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

record_finalization_failure() {
  local result=$?
  trap - EXIT
  if [[ $result != 0 ]]; then
    printf 'NICo lab finalization failed (exit %s); collecting diagnostics.\n' "$result" >&2
    if ! KUBECONFIG=/var/snap/microk8s/current/credentials/client.config \
        timeout --kill-after=5s 150s sh \
        "${VM_NICO_NETWORK_DIAGNOSTICS_COMMAND:-/usr/local/libexec/vm-nico-record-network-state}" >&2; then
      echo 'warning: NICo network snapshot is incomplete; preserving finalization failure' >&2
    fi
    if ! KUBECONFIG=/var/snap/microk8s/current/credentials/client.config \
        timeout --kill-after=5s 180s \
        "${NICO_LOCAL_REGISTRATION_DIAGNOSTICS_COMMAND:-/usr/local/libexec/nico-local-record-registration-state}" >&2; then
      echo 'warning: NICo registration snapshot is incomplete; preserving finalization failure' >&2
    fi
  fi
  exit "$result"
}
trap record_finalization_failure EXIT

report_bfb_selection() {
  local expected_name=$1 expected_url=$2
  shift 2
  printf '  expected BFB: %s\n  expected image URL: %s\n' "$expected_name" "$expected_url" >&2
  if ! "$@" get bfbs.provisioning.dpu.nvidia.com -n dpf-operator-system \
    --request-timeout=15s -o 'custom-columns=NAME:.metadata.name,URL:.spec.url' >&2; then
    echo 'warning: could not list BFB selections' >&2
  fi
  if ! "$@" get dpudeployments -n dpf-operator-system --request-timeout=15s \
    -o 'custom-columns=NAME:.metadata.name,BFB:.spec.dpus.bfb' >&2; then
    echo 'warning: could not read DPUDeployment selections' >&2
  fi
  # Do not print the complete site config: only its BFB selection is relevant.
  if ! "$@" get configmap nico-api-site-config-files -n nico-system \
    --request-timeout=15s -o json |
    jq -r '.data | to_entries[] | select(.key | endswith("site-config.toml")) |
      .key, (.value | split("\n")[] | select(test("^[ \\t]*bfb_url[ \\t]*=")))' >&2; then
    echo 'warning: could not read configured BFB URLs' >&2
  fi
  if ! "$@" get pods -n nico-system \
    -l 'app.kubernetes.io/component=api,app.kubernetes.io/name=nico-api,pod-template-hash' \
    --request-timeout=15s -o wide >&2; then
    echo 'warning: could not inspect NICo API pods' >&2
  fi
  if ! "$@" exec -n nico-system deployment/nico-api --request-timeout=15s -- \
    sh -c 'grep -H "^[[:space:]]*bfb_url[[:space:]]*=" \
      /etc/nico/nico-api/site/nico-api-site-config.toml \
      /etc/forge/carbide-api/site/carbide-api-site-config.toml' >&2; then
    echo 'warning: could not read API-mounted BFB URLs' >&2
  fi
}

cloud-init status --wait
/snap/bin/microk8s status --wait-ready
/usr/local/libexec/vm-nico-wait-registry
# Apply the example's final service VIPs before publishing artifacts and
# capturing the lab image. First boot validates this topology instead of
# mutating Helm values while DNS is already serving the parent image's VIPs.
/usr/local/libexec/nico-local-image-topology bake /tmp/nico-local-topology.json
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
/usr/local/libexec/nico-local-start-site-agent

provisioning_mode=
IFS= read -r provisioning_mode </usr/share/nico/provisioning-mode

/usr/local/libexec/nico-local-build-pxe-artifacts
if [ -s /tmp/nico-local-dpu-image.vmi ]; then
  publish_arguments=(/tmp/nico-local-dpu-image.vmi)
  if [ -s /tmp/nico-local-host-image.vmi ]; then
    publish_arguments+=(/tmp/nico-local-host-image.vmi)
  fi
  if [ "$provisioning_mode" = dpf ]; then
    NICO_LOCAL_DPU_IMAGE_AS_BFB=true \
      /usr/local/libexec/nico-local-publish-dpu-image "${publish_arguments[@]}"
  else
    /usr/local/libexec/nico-local-publish-dpu-image "${publish_arguments[@]}"
  fi
fi
if [ "$provisioning_mode" = dpf ]; then
  # The artifact publisher replaces a mutable local tag, but the running PXE
  # pod still serves the image pulled before the DPU and host layers existed.
  # Refresh only the PXE pod template here so DPF can download and validate the
  # newly published BFB before finalization captures the cluster.
  set -a
  . /etc/vm/environment
  set +a
  : "${NICO_LOCAL_HOST_ARCH:?NICO_LOCAL_HOST_ARCH is required}"
  pxe_artifact_image=localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts
  pxe_image=$(
    /snap/bin/microk8s kubectl get deployment nico-pxe -n nico-system \
      -o jsonpath='{.spec.template.spec.containers[?(@.name=="nico-pxe")].image}'
  )
  [[ -n "$pxe_image" ]] || {
    echo 'nico-pxe deployment is missing its application image' >&2
    exit 1
  }
  pxe_patch=$(jq -c --arg image "$pxe_artifact_image" \
    --arg pxe_image "$pxe_image" --arg host_arch "$NICO_LOCAL_HOST_ARCH" '
      .spec.template.spec.initContainers[0].image = $image |
      (.spec.template.spec.initContainers[] |
        select(.name == "nico-local-pxe-artifacts") | .env[]? |
        select(.name == "NICO_LOCAL_HOST_ARCH") | .value) = $host_arch |
      (.spec.template.spec.containers[] |
        select(.name == "nico-local-tftp") | .image) = $image |
      (.spec.template.spec.containers[] |
        select(.name == "nico-local-pxe-http-80") | .image) = $pxe_image
    ' /usr/share/nico-local/k8s/pxe-patch.json)
  /snap/bin/microk8s kubectl patch deployment nico-pxe -n nico-system \
    --type strategic -p "$pxe_patch" >/dev/null
  # The local artifact tag is deliberately mutable. Force a new pod template
  # even when a retained lab republishes that same tag so imagePullPolicy=Always
  # resolves its new registry digest.
  /snap/bin/microk8s kubectl rollout restart deployment/nico-pxe \
    -n nico-system >/dev/null
  /snap/bin/microk8s kubectl rollout status deployment/nico-pxe \
    -n nico-system --timeout=15m
fi
NICO_LOCAL_KUBECTL_BIN=/snap/microk8s/current/kubectl \
NICO_LOCAL_KUBECONFIG=/var/snap/microk8s/current/credentials/client.config \
  /usr/local/libexec/nico-local-configure-dpf-bfb
if [ "$provisioning_mode" = dpf ]; then
  # The lab owns this chart; NICo's images and networking values remain native.
  # Publish before selecting it, after the final Helm writer of the site config.
  for file in cni-image.tar.gz cni-image.id cni-image.ref; do
    [[ -s /tmp/cni-image/$file ]] || {
      echo "missing image-build OVS CNI artifact: $file" >&2
      exit 1
    }
  done
  bash /tmp/cni-image/publish.sh /tmp/cni-image
  install -d -m 0755 /usr/share/nico-local/ovs-cni
  install -m 0644 /tmp/cni-image/cni-cluster.ref \
    /usr/share/nico-local/ovs-cni/cni-cluster.ref
  install -m 0755 /tmp/cni-image/configure.sh \
    /usr/share/nico-local/ovs-cni/configure.sh
  KUBECTL_BIN=/snap/microk8s/current/kubectl \
    KUBECONFIG=/var/snap/microk8s/current/credentials/client.config \
    bash /usr/share/nico-local/ovs-cni/configure.sh
  cp -a /tmp/hbn-chart /usr/share/nico-local/hbn-chart
  cp -a /tmp/dpu-hardware-chart /usr/share/nico-local/dpu-hardware-chart
  bash /usr/share/nico-local/hbn-chart/tools/publish.sh oci://localhost:32000/nico --plain-http
  CHART_DIRECTORY=/usr/share/nico-local/dpu-hardware-chart \
    bash /usr/share/nico-local/hbn-chart/tools/publish.sh oci://localhost:32000/nico --plain-http
  bash /usr/share/nico-local/dpu-hardware-chart/tools/configure.sh
  NICO_LOCAL_KUBECTL_BIN=/snap/microk8s/current/kubectl \
  NICO_LOCAL_KUBECONFIG=/var/snap/microk8s/current/credentials/client.config \
    bash /usr/share/nico-local/hbn-chart/tools/configure-site.sh
fi
# NICo reads [dpf] only at process startup. Replace the single API pod so the
# final image captures the BFB and DPUDeployment selected from the built DPU
# artifact. Stop the old process before starting its replacement: force-delete
# can leave it serving site-agent gRPC connections after the new pod is Ready.
# Scaling through zero also avoids a second 8 GiB rolling-surge pod.
api_replicas=$(/snap/bin/microk8s kubectl get deployment/nico-api -n nico-system \
  -o jsonpath='{.spec.replicas}')
[[ "$api_replicas" =~ ^[1-9][0-9]*$ ]] || {
  echo 'NICo API must have a positive replica count before finalization' >&2
  exit 1
}
bash /tmp/nico-local-quiesce-deployment nico-system nico-api
/snap/bin/microk8s kubectl scale deployment/nico-api -n nico-system \
  --replicas="$api_replicas" >/dev/null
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
dpu_image_url=http://nico-pxe-external.nico-system.svc.cluster.local:8080/public/blobs/internal/dpu-image/layers/$dpu_top_digest/disk.bfb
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
  report_bfb_selection "$dpu_bfb_name" "$dpu_image_url" /snap/bin/microk8s kubectl
  exit 1
fi
if ! /snap/bin/microk8s kubectl wait bfb/"$dpu_bfb_name" \
  -n dpf-operator-system --for=condition=Ready --timeout=15m; then
  report_bfb_selection "$dpu_bfb_name" "$dpu_image_url" /snap/bin/microk8s kubectl
  exit 1
fi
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
  report_bfb_selection "$dpu_bfb_name" "$dpu_image_url" /snap/bin/microk8s kubectl
  exit 1
fi
NICO_LOCAL_KUBECTL_BIN=/snap/microk8s/current/kubectl \
NICO_LOCAL_KUBECONFIG=/var/snap/microk8s/current/credentials/client.config \
  /usr/local/libexec/nico-local-configure-host-os

# Capture attached applications at zero replicas. Finalization stages their
# Multus configuration; first boot starts API and REST, installs fresh registry
# trust, and then activates discovery before owner enrollment.
quiesce_deployment() {
  bash /tmp/nico-local-quiesce-deployment "$1" "$2"
}
for deployment in nico-api nico-pxe nico-dhcp nico-bmc-proxy; do
  quiesce_deployment nico-system "$deployment"
done
quiesce_deployment nico-rest nico-rest-api

# All addresses, network names, PXE URLs, and host inventory are build inputs.
# Stage pod templates with replicas at zero; the real VM bridges are only
# required when first boot starts the applications.
/usr/local/libexec/nico-local-image-topology stage /usr/share/nico-local/image-topology.json

docker system prune --all --force --volumes
rm -rf /var/cache/nico-local-mkosi

# Booting this child during construction consumes the control-plane image's staged
# certificate refresh. Restage it so the first real lab boot refreshes against
# the cloud-init-configured admin and fabric topology.
/usr/local/libexec/vm-nico-prepare-certificate-refresh

rm -f /tmp/nico-local-dpu-image.vmi /tmp/nico-local-host-image.vmi \
  /tmp/nico-local-quiesce-deployment /tmp/cni-image/cni-image.tar.gz

cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
sync
fstrim --all --verbose
