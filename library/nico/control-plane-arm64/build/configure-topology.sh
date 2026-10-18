#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

environment_file=${VM_NICO_ENVIRONMENT_FILE:-/etc/vm/environment}
prepare_values=${VM_NICO_PREPARE_CORE_VALUES_COMMAND:-/usr/local/libexec/vm-nico-prepare-core-values}
configure_api_rollout=${VM_NICO_CONFIGURE_API_ROLLOUT_COMMAND:-/usr/local/libexec/vm-nico-configure-api-rollout}
metallb_template=${VM_NICO_METALLB_TEMPLATE:-/usr/share/nico/metallb-config.yaml}
microk8s=${VM_NICO_MICROK8S_COMMAND:-/snap/bin/microk8s}
source_dir=${VM_NICO_SOURCE_DIR:-/opt/nico}
runtime_dir=${VM_NICO_TOPOLOGY_RUNTIME_DIR:-/run/vm-nico-topology}
image_registry_file=${VM_NICO_IMAGE_REGISTRY_FILE:-/usr/share/nico/image-registry}
image_tag_file=${VM_NICO_IMAGE_TAG_FILE:-/usr/share/nico/image-tag}
provisioning_mode_file=${VM_NICO_PROVISIONING_MODE_FILE:-/usr/share/nico/provisioning-mode}
control_plane_architecture=${VM_NICO_CONTROL_PLANE_ARCHITECTURE:-$(dpkg --print-architecture)}
helm_upgrade_attempts=${VM_NICO_HELM_UPGRADE_ATTEMPTS:-3}
helm_upgrade_retry_seconds=${VM_NICO_HELM_UPGRADE_RETRY_SECONDS:-5}
api_delete_attempts=${VM_NICO_API_DELETE_ATTEMPTS:-120}
api_delete_retry_seconds=${VM_NICO_API_DELETE_RETRY_SECONDS:-5}

case "$helm_upgrade_attempts" in
  ''|*[!0-9]*|0)
    echo "VM_NICO_HELM_UPGRADE_ATTEMPTS must be a positive integer" >&2
    exit 1
    ;;
esac
case "$helm_upgrade_retry_seconds" in
  ''|*[!0-9]*)
    echo "VM_NICO_HELM_UPGRADE_RETRY_SECONDS must be a non-negative integer" >&2
    exit 1
    ;;
esac
case "$api_delete_attempts" in
  ''|*[!0-9]*|0)
    echo "VM_NICO_API_DELETE_ATTEMPTS must be a positive integer" >&2
    exit 1
    ;;
esac
case "$api_delete_retry_seconds" in
  ''|*[!0-9]*)
    echo "VM_NICO_API_DELETE_RETRY_SECONDS must be a non-negative integer" >&2
    exit 1
    ;;
esac

set -a
. "$environment_file"
set +a

case "${NICO_CONFIGURE_TOPOLOGY:-false}" in
  true) ;;
  false) exit 0 ;;
  *) echo "NICO_CONFIGURE_TOPOLOGY must be true or false" >&2; exit 1 ;;
esac
case "${VM_NICO_DEFER_APPLICATION_START:-false}" in
  true|false) ;;
  *) echo "VM_NICO_DEFER_APPLICATION_START must be true or false" >&2; exit 1 ;;
esac

: "${NICO_SITE_METALLB_INTERNAL_RANGE:?NICO_SITE_METALLB_INTERNAL_RANGE is required}"
: "${NICO_SITE_METALLB_EXTERNAL_RANGE:?NICO_SITE_METALLB_EXTERNAL_RANGE is required}"

image_registry=$(cat "$image_registry_file")
image_tag=$(cat "$image_tag_file")
NICO_PROVISIONING_MODE=$(cat "$provisioning_mode_file")
case "$NICO_PROVISIONING_MODE" in
  dpf|pxe) ;;
  *) echo "NICo image provisioning mode must be dpf or pxe" >&2; exit 1 ;;
esac
export NICO_PROVISIONING_MODE
values=$runtime_dir/nico-core-values.yaml
metallb=$runtime_dir/metallb-config.yaml

install -d -m 0700 "$runtime_dir"
python3 "$prepare_values" \
  "$source_dir/helm-prereqs/values/nico-core.yaml" \
  "$values" \
  "$image_registry" \
  "$image_tag" \
  "$control_plane_architecture"
sed \
  -e "s|NICO_SITE_METALLB_INTERNAL_RANGE|$NICO_SITE_METALLB_INTERNAL_RANGE|g" \
  -e "s|NICO_SITE_METALLB_EXTERNAL_RANGE|$NICO_SITE_METALLB_EXTERNAL_RANGE|g" \
  "$metallb_template" >"$metallb"

"$microk8s" status --wait-ready >/dev/null
"$microk8s" kubectl apply -f "$metallb" >/dev/null
helm_upgrade_attempt=1
while :; do
  if (
    cd "$source_dir"
    set -- "$microk8s" helm3 upgrade nico ./helm \
      --namespace nico-system \
      -f "$values" \
      --set-string "global.image.repository=$image_registry/nvmetal-carbide" \
      --set-string "global.image.tag=$image_tag" \
      --timeout 600s
    if [ "${VM_NICO_DEFER_APPLICATION_START:-false}" = true ]; then
      # NICo-local attaches these deployments to runtime-created Multus
      # networks. Keep them stopped until that configuration is complete.
      set -- "$@" \
        --set nico-api.replicas=0 \
        --set nico-bmc-proxy.replicas=0 \
        --set nico-dhcp.replicas=0 \
        --set nico-pxe.replicas=0
    fi
    if [ "$NICO_PROVISIONING_MODE" = dpf ]; then
      set -- "$@" --set nico-api.dpf.rbacCreate=true
    fi
    "$@"
  ); then
    break
  fi
  if [ "$helm_upgrade_attempt" -ge "$helm_upgrade_attempts" ]; then
    echo "NICo topology Helm upgrade failed after $helm_upgrade_attempt attempts" >&2
    exit 1
  fi
  echo "warning: NICo topology Helm upgrade failed (attempt $helm_upgrade_attempt/$helm_upgrade_attempts); retrying in ${helm_upgrade_retry_seconds}s" >&2
  sleep "$helm_upgrade_retry_seconds"
  helm_upgrade_attempt=$((helm_upgrade_attempt + 1))
done
# ConfigMap changes do not reload Unbound's in-memory forwarders or records.
# Restart after Helm applies the current VM's DNS, including deferred startup.
"$microk8s" kubectl rollout restart deployment/nico-unbound -n nico-system >/dev/null
"$microk8s" kubectl rollout status deployment/nico-unbound -n nico-system --timeout=5m >/dev/null
VM_NICO_MICROK8S_COMMAND="$microk8s" sh "$configure_api_rollout"
if [ "${VM_NICO_DEFER_APPLICATION_START:-false}" = true ]; then
  exit 0
fi
# A site-config-only Helm change does not alter the pod template. Replace the
# API replicas without a surge so they read the cloud-init topology before
# discovery begins. A rolling restart would require a second 8 GiB API pod,
# which cannot be scheduled on the single-node control-plane image.
api_replicas=$("$microk8s" kubectl get deployment/nico-api \
  -n nico-system -o jsonpath='{.spec.replicas}')
case "$api_replicas" in
  ''|*[!0-9]*)
    echo "nico-api returned an invalid replica count: $api_replicas" >&2
    exit 1
    ;;
esac
api_restore_required=true
restore_api_replicas() {
  if [ "$api_restore_required" = true ]; then
    "$microk8s" kubectl scale deployment/nico-api \
      -n nico-system --replicas="$api_replicas" >/dev/null
  fi
}
restore_api_on_exit() {
  status=$?
  trap - EXIT HUP INT TERM
  if ! restore_api_replicas; then
    echo "nico-api replica count could not be restored" >&2
    echo "  desired replicas: $api_replicas" >&2
    echo "  hint: scale deployment/nico-api to the desired replica count" >&2
    exit 1
  fi
  exit "$status"
}
trap restore_api_on_exit EXIT HUP INT TERM
"$microk8s" kubectl scale deployment/nico-api \
  -n nico-system --replicas=0 >/dev/null
"$microk8s" kubectl delete pod \
  -n nico-system \
  -l 'app.kubernetes.io/component=api,app.kubernetes.io/name=nico-api,pod-template-hash' \
  --grace-period=30 --wait=false >/dev/null
api_delete_attempt=1
while :; do
  api_pods=
  if api_pods=$("$microk8s" kubectl get pod \
      -n nico-system \
      -l 'app.kubernetes.io/component=api,app.kubernetes.io/name=nico-api,pod-template-hash' \
      -o name); then
    if [ -z "$api_pods" ]; then
      break
    fi
  else
    echo "warning: nico-api pod deletion status is unavailable (attempt $api_delete_attempt/$api_delete_attempts); retrying in ${api_delete_retry_seconds}s" >&2
  fi
  if [ "$api_delete_attempt" -ge "$api_delete_attempts" ]; then
    echo "nico-api pods were not deleted after $api_delete_attempt attempts" >&2
    exit 1
  fi
  sleep "$api_delete_retry_seconds"
  api_delete_attempt=$((api_delete_attempt + 1))
done
restore_api_replicas
api_restore_required=false
trap - EXIT HUP INT TERM
"$microk8s" kubectl rollout status deployment/nico-api \
  -n nico-system --timeout=10m >/dev/null
