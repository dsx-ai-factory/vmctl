#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

install -m 0755 /tmp/vm-nico-record-network-state \
  /usr/local/libexec/vm-nico-record-network-state

export KUBECONFIG=/home/vm/.kube/config
source_dir=/opt/nico
registry=$(cat /usr/share/nico/image-registry)
image_tag=$(cat /usr/share/nico/image-tag)
control_plane_architecture=$(dpkg --print-architecture)
set -a
. /tmp/nico-topology.env
set +a
. /tmp/nico-control-plane-defaults
export NICO_PROVISIONING_MODE

case "$NICO_PROVISIONING_MODE" in
  dpf|pxe) ;;
  *) echo "NICO_PROVISIONING_MODE must be dpf or pxe" >&2; exit 2 ;;
esac

cloud-init status --wait
/snap/bin/microk8s status --wait-ready
if [[ "$NICO_PROVISIONING_MODE" == dpf ]]; then
  sh /tmp/vm-nico-enable-bootstrap-token-auth
fi
# NICo's operator charts use this standard label to target control-plane nodes.
# MicroK8s only applies its own microk8s-controlplane label by default.
/snap/bin/microk8s kubectl label nodes --all \
  node-role.kubernetes.io/control-plane= --overwrite
test -d "$source_dir"
/usr/local/libexec/vm-nico-wait-registry
sh /tmp/nico-preload-core-image \
  "$registry" "$image_tag" "$control_plane_architecture"

# NICo's prerequisite defaults are production-sized and HA. This reusable
# single-node control plane uses one Vault/Raft member and the upstream
# PostgreSQL chart's documented single-instance mode.
python3 /tmp/nico-prepare-prereqs-values \
  "$source_dir/helm-prereqs/operators/values/vault.yaml" \
  "$source_dir/helm-prereqs/values.yaml" \
  "$source_dir/helm-prereqs/unseal_vault.sh" \
  "$source_dir/helm-prereqs/preflight.sh" \
  "$source_dir/helm-prereqs/operators/values/postgres-operator.yaml" \
  "$source_dir/helm-prereqs/values/nico-rest.yaml" \
  "$source_dir/rest-api/temporal-helm/temporal/values-kind.yaml" \
  "$source_dir/rest-api/deploy/kustomize/base/postgres/statefulset.yaml"
python3 /tmp/nico-prepare-keycloak \
  "$source_dir/helm-prereqs/keycloak/deployment.yaml" \
  "$source_dir/helm-prereqs/keycloak/setup.sh"

export NICO_CORE_IMAGE_TAG="$image_tag"
export NICO_REST_IMAGE_TAG="$image_tag"
export NICO_IMAGE_REGISTRY="$registry"
unset NICO_INSTALL_DPF NICO_SKIP_DPF
if [[ "$NICO_PROVISIONING_MODE" == dpf ]]; then
  export NICO_INSTALL_DPF=true
else
  export NICO_SKIP_DPF=true
fi
python3 /tmp/nico-prepare-core-values \
  "$source_dir/helm-prereqs/values/nico-core.yaml" \
  /tmp/nico-core-values.yaml \
  "$registry" \
  "$image_tag" \
  "$control_plane_architecture"
sed \
  -e "s|NICO_SITE_METALLB_INTERNAL_RANGE|$NICO_SITE_METALLB_INTERNAL_RANGE|g" \
  -e "s|NICO_SITE_METALLB_EXTERNAL_RANGE|$NICO_SITE_METALLB_EXTERNAL_RANGE|g" \
  /tmp/nico-metallb-config >/tmp/nico-metallb-rendered.yaml
bash /tmp/vm-nico-install-prerequisites \
  "$source_dir/helm-prereqs/setup.sh" \
  /tmp/nico-core-values.yaml \
  /tmp/nico-metallb-rendered.yaml \
  "$NICO_PROVISIONING_MODE"

sh /tmp/nico-configure-api-rollout
/snap/bin/microk8s kubectl rollout status \
  deployment/nico-api -n nico-system --timeout=15m
/snap/bin/microk8s kubectl rollout status \
  deployment/nico-rest-api -n nico-rest --timeout=15m

install -m 0755 /tmp/vm-nico-configure-runtime \
  /usr/local/libexec/vm-nico-configure-runtime
install -m 0644 /tmp/vm-nico-configure-runtime.service \
  /etc/systemd/system/vm-nico-configure-runtime.service
install -m 0755 /tmp/vm-nico-configure-topology \
  /usr/local/libexec/vm-nico-configure-topology
install -m 0755 /tmp/nico-configure-api-rollout \
  /usr/local/libexec/vm-nico-configure-api-rollout
install -m 0755 /tmp/nico-prepare-core-values \
  /usr/local/libexec/vm-nico-prepare-core-values
install -d -m 0755 /usr/share/nico
printf '%s\n' "$NICO_PROVISIONING_MODE" >/usr/share/nico/provisioning-mode
install -m 0644 /tmp/nico-metallb-config \
  /usr/share/nico/metallb-config.yaml
install -m 0755 /tmp/vm-nico-prepare-certificate-refresh \
  /usr/local/libexec/vm-nico-prepare-certificate-refresh
install -m 0755 /tmp/vm-nico-refresh-certificates \
  /usr/local/libexec/vm-nico-refresh-certificates
install -m 0755 /tmp/vm-nico-unseal-vault \
  /usr/local/libexec/vm-nico-unseal-vault
install -m 0644 /tmp/vm-nico-vault-unseal.service \
  /etc/systemd/system/vm-nico-vault-unseal.service
systemctl enable vm-nico-vault-unseal.service
systemctl enable vm-nico-configure-runtime.service

mv /usr/local/libexec/vm-first-boot \
  /usr/local/libexec/vm-nico-deps-first-boot
install -m 0755 /tmp/vm-nico-first-boot /usr/local/libexec/vm-first-boot
/usr/local/libexec/vm-nico-prepare-certificate-refresh

docker system prune --all --force --volumes
apt-get clean
rm -rf /var/lib/apt/lists/*
rm -f \
  /tmp/nico-core-values.yaml \
  /tmp/nico-control-plane-defaults \
  /tmp/nico-configure-api-rollout \
  /tmp/vm-nico-enable-bootstrap-token-auth \
  /tmp/nico-preload-core-image \
  /tmp/nico-metallb-rendered.yaml \
  /tmp/nico-topology.env
sync
fstrim --all --verbose

cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
