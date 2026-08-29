#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

source /tmp/nico-local-build-defaults
export DEBIAN_FRONTEND=noninteractive
export KUBECONFIG=/home/vm/.kube/config
source_dir=/opt/nico
registry=localhost:32000/nico

reclaim_build_space() {
  docker system prune --all --force --volumes
  sync
  fstrim --all --verbose
}

cloud-init status --wait
if ! snap list microk8s >/dev/null 2>&1; then
  hostnamectl set-hostname nico-control-plane
  install -d -m 0755 /etc/vm
  if [[ ! -f /etc/vm/environment ]]; then
    : >/etc/vm/environment
  fi
  /usr/local/libexec/vm-first-boot
fi
/snap/bin/microk8s status --wait-ready
snap restart microk8s
timeout --foreground 900 /snap/bin/microk8s status --wait-ready
kubernetes_node=nico-control-plane
/snap/bin/microk8s kubectl wait \
  --for=condition=Ready "node/$kubernetes_node" --timeout=5m
nodes=$(/snap/bin/microk8s kubectl get nodes -o name)
if [[ "$nodes" != "node/$kubernetes_node" ]]; then
  /snap/bin/microk8s kubectl get nodes -o wide
  echo "MicroK8s image must contain only node/$kubernetes_node" >&2
  exit 1
fi
/snap/bin/microk8s kubectl rollout status deployment/coredns \
  -n kube-system --timeout=10m
/snap/bin/microk8s kubectl rollout status deployment/hostpath-provisioner \
  -n kube-system --timeout=10m
/snap/bin/microk8s kubectl rollout status daemonset/kube-multus-ds \
  -n kube-system --timeout=10m
/snap/bin/microk8s enable registry
for attempt in {1..90}; do
  if curl --fail --silent --show-error http://localhost:32000/v2/ >/dev/null 2>&1; then
    break
  fi
  if [[ "$attempt" -eq 90 ]]; then
    curl --fail --silent --show-error http://localhost:32000/v2/ >/dev/null
  fi
  if [[ "$attempt" -eq 10 ]]; then
    /snap/bin/microk8s kubectl get nodes,pods,persistentvolumeclaims \
      --all-namespaces -o wide ||
      echo "warning: failed to inspect MicroK8s registry scheduling state" >&2
    /snap/bin/microk8s kubectl describe deployment/registry \
      -n container-registry ||
      echo "warning: failed to describe the MicroK8s registry deployment" >&2
    /snap/bin/microk8s kubectl get events -n container-registry \
      --sort-by=.lastTimestamp ||
      echo "warning: failed to inspect MicroK8s registry events" >&2
  fi
  echo "MicroK8s registry is not ready on attempt $attempt; retrying" >&2
  sleep 2
done

apt-get update
apt-get install -y --no-install-recommends \
  ca-certificates curl docker-buildx docker.io git golang-go jq make openssh-client patch
systemctl enable --now docker.service

# Upstream setup.sh installs Helmfile by querying GitHub's unauthenticated
# latest-release API when the command is absent. Pin and verify it here so the
# guest build is deterministic and does not depend on that rate-limited API.
helmfile_version=1.7.2
helmfile_sha256=7f09def5bfc6ebd33cbfded74c19f4e58757b0f44887902663d5dc67ac640ff5
helmfile_archive=/tmp/helmfile_${helmfile_version}_linux_amd64.tar.gz
curl --fail --location --silent --show-error \
  --output "$helmfile_archive" \
  "https://github.com/helmfile/helmfile/releases/download/v${helmfile_version}/helmfile_${helmfile_version}_linux_amd64.tar.gz"
printf '%s  %s\n' "$helmfile_sha256" "$helmfile_archive" | sha256sum --check --strict
tar -xzf "$helmfile_archive" -C /usr/local/bin helmfile
rm -f "$helmfile_archive"
helmfile --version

rm -rf "$source_dir"
git clone --depth 1 --branch "$NICO_BRANCH" --recurse-submodules \
  --shallow-submodules "$NICO_REPOSITORY" "$source_dir"

# NICo's prerequisite defaults are production-sized and HA. This one-node lab
# uses one Vault/Raft member and the upstream PostgreSQL chart's documented
# single-instance mode, which also requires synchronous mode to be disabled.
python3 /tmp/nico-local-prepare-prereqs-values \
  "$source_dir/helm-prereqs/operators/values/vault.yaml" \
  "$source_dir/helm-prereqs/values.yaml" \
  "$source_dir/helm-prereqs/unseal_vault.sh" \
  "$source_dir/helm-prereqs/preflight.sh"

make -C "$source_dir" images-core \
  IMAGE_REGISTRY="$registry" \
  IMAGE_TAG="$NICO_IMAGE_TAG" \
  NICO_ARCHES=amd64 \
  VERSION=v0.0.0-vm \
  CI_COMMIT_SHORT_SHA=nico-local

# The upstream image build publishes Core as "nico", while setup.sh deploys
# the umbrella chart with a fixed "nvmetal-carbide" repository suffix. Publish
# that deployment alias in the guest registry before Helm runs so the
# pre-install database migration Job can pull the locally built Core image.
docker buildx imagetools create \
  --tag "$registry/nvmetal-carbide:$NICO_IMAGE_TAG" \
  "$registry/nico:$NICO_IMAGE_TAG"

# The pushed Core image is durable in MicroK8s' registry. Reclaim its much
# larger Rust build cache before compiling the REST services.
reclaim_build_space

# Upstream's REST_IMAGES variable lets us retain its canonical image build and
# manifest-publishing workflow while bounding peak disk use. Each pushed image
# is durable in MicroK8s' registry, so discard its Go build cache before moving
# to the next service.
rest_images=(
  nico-rest-api
  nico-rest-workflow
  nico-rest-site-manager
  nico-rest-site-agent
  nico-rest-db
  nico-rest-cert-manager
  nico-flow
  nico-psm
  nico-nsm
  nico-mcp
)
for image in "${rest_images[@]}"; do
  for attempt in {1..3}; do
    if make -C "$source_dir/rest-api" docker-build \
      IMAGE_REGISTRY="$registry" \
      IMAGE_TAG="$NICO_IMAGE_TAG" \
      DOCKER_ARCHES=amd64 \
      REST_IMAGES="$image"; then
      break
    fi
    if [[ "$attempt" -eq 3 ]]; then
      echo "ERROR: failed to build REST image $image after 3 attempts" >&2
      exit 1
    fi
    echo "warning: REST image $image build attempt $attempt failed; retrying" >&2
    sleep $((attempt * 5))
  done
  reclaim_build_space
done

install -m 0755 /tmp/nico-local-build-arm64 \
  /tmp/nico-local-build-dhcp-server /tmp/nico-local-build-dpu-agent /usr/local/libexec/
install -m 0644 /tmp/arm64-services.Dockerfile /usr/local/libexec/arm64-services.Dockerfile
install -d -m 0755 /usr/local/libexec/nico-local-bmc-mock
install -m 0755 /tmp/nico-local-bmc-mock-build \
  /usr/local/libexec/nico-local-bmc-mock/build.sh
install -m 0644 /tmp/nico-local-bmc-mock-source.env \
  /usr/local/libexec/nico-local-bmc-mock/source.env
install -m 0644 /tmp/nico-local-bmc-mock-configurable-dpu-firmware.patch \
  /usr/local/libexec/nico-local-bmc-mock/configurable-dpu-firmware.patch
NICO_LOCAL_BUILD_VERSION=v0.0.0-vm \
  /usr/local/libexec/nico-local-build-arm64 "$source_dir"
/usr/local/libexec/nico-local-bmc-mock/build.sh \
  "$registry/bmc-mock:nico-local"
NICO_LOCAL_DHCP_SERVER_BUILD_IMAGE="$registry/forge-dhcp-server:nico-local" \
  /usr/local/libexec/nico-local-build-dhcp-server "$source_dir"
NICO_LOCAL_DPU_AGENT_BUILD_IMAGE="$registry/forge-dpu-agent:nico-local" \
  /usr/local/libexec/nico-local-build-dpu-agent "$source_dir"
docker buildx build --platform linux/amd64 --push \
  --tag "$registry/nico-local-unbound:nico-local" \
  - < /tmp/nico-local-unbound-Dockerfile

# Keycloak is part of the immutable control-plane payload too. Mirror the
# upstream image into the guest registry so deployment and later restarts do
# not depend on quay.io or on the upstream development pull-secret placeholder.
docker pull --platform linux/amd64 quay.io/keycloak/keycloak:24.0
docker tag quay.io/keycloak/keycloak:24.0 "$registry/keycloak:24.0"
docker push "$registry/keycloak:24.0"
docker image rm quay.io/keycloak/keycloak:24.0 "$registry/keycloak:24.0"
python3 /tmp/nico-local-prepare-keycloak \
  "$source_dir/helm-prereqs/keycloak/deployment.yaml" \
  "$source_dir/helm-prereqs/keycloak/setup.sh"

export NICO_CORE_IMAGE_TAG="$NICO_IMAGE_TAG"
export NICO_REST_IMAGE_TAG="$NICO_IMAGE_TAG"
export NICO_IMAGE_REGISTRY="$registry"
export NICO_SKIP_DPF=true
export NICO_DPF_BMC_ROOT_PASSWORD=nico-local-rotated
python3 /tmp/nico-local-prepare-core-values \
  "$source_dir/helm-prereqs/values/nico-core.yaml" \
  /tmp/nico-local-core-values.yaml
"$source_dir/helm-prereqs/setup.sh" -y --skip-dpf \
  --core-values /tmp/nico-local-core-values.yaml \
  --metallb-config /tmp/nico-local-metallb-config </dev/null

/snap/bin/microk8s kubectl rollout status \
  deployment/nico-api -n nico-system --timeout=15m
/snap/bin/microk8s kubectl rollout status \
  deployment/nico-rest-api -n nico-rest --timeout=15m

head_ref=$(sed -n 's/^ref: //p' "$source_dir/.git/HEAD")
test -n "$head_ref"
source_revision=$(cat "$source_dir/.git/$head_ref")
case "$source_revision" in
  *[!0-9a-f]*|'') echo "cloned NICo source revision is invalid: $source_revision" >&2; exit 1 ;;
  *) ;;
esac
if [[ ${#source_revision} -ne 40 ]]; then
  echo "cloned NICo source revision is not a full commit ID: $source_revision" >&2
  exit 1
fi
case "$NICO_IMAGE_TAG" in
  *[!A-Za-z0-9_.-]*|'') echo "NICo image tag is invalid: $NICO_IMAGE_TAG" >&2; exit 1 ;;
  *) ;;
esac
install -d -m 0755 /usr/share/nico-local /usr/local/libexec
printf '%s\n' "$NICO_REPOSITORY" >/usr/share/nico-local/source-repository
printf '%s\n' "$source_revision" >/usr/share/nico-local/source-revision
printf '%s\n' "$NICO_IMAGE_TAG" >/usr/share/nico-local/image-tag
install -m 0755 \
  "$source_dir/target-arm64-local/aarch64-unknown-linux-gnu/release/forge-scout" \
  /usr/share/nico-local/forge-scout
install -d -m 0755 \
  /usr/share/nico-local/boot-artifacts \
  /usr/share/nico-local/k8s \
  /usr/share/nico-local/source
install -m 0755 /tmp/nico-local-build-pxe-artifacts \
  /usr/local/libexec/nico-local-build-pxe-artifacts
install -m 0644 /tmp/nico-local-pxe-Dockerfile \
  /usr/share/nico-local/boot-artifacts/Dockerfile
install -m 0644 /tmp/nico-local-pxe-dhcp.network \
  /usr/share/nico-local/boot-artifacts/dhcp.network
install -m 0755 /tmp/nico-local-pxe-disk-imaging \
  /usr/share/nico-local/boot-artifacts/disk-imaging.sh
go build -trimpath -o /usr/share/nico-local/boot-artifacts/nico-local-tftpd \
  /tmp/nico-local-tftpd.go
cp -a "$source_dir/pxe" /usr/share/nico-local/source/pxe
install -m 0755 /tmp/nico-local-attach \
  /usr/share/nico-local/attach-nico.sh
install -m 0755 /tmp/nico-local-detach \
  /usr/share/nico-local/detach-nico.sh
install -m 0755 /tmp/nico-local-seed-credentials \
  /usr/share/nico-local/seed-credentials.sh
install -m 0755 /tmp/nico-local-provision \
  /usr/share/nico-local/provision.sh
install -m 0755 /tmp/nico-local-provision-lab \
  /usr/share/nico-local/provision-lab.sh
install -m 0644 \
  /tmp/nico-local-networks.yaml \
  /usr/share/nico-local/k8s/networks.yaml
install -m 0644 \
  /tmp/nico-local-dhcp-relay.yaml \
  /usr/share/nico-local/k8s/dhcp-relay.yaml
install -m 0644 \
  /tmp/nico-local-pxe-patch.json \
  /usr/share/nico-local/k8s/pxe-patch.json

# The deployed images live in MicroK8s' registry. Docker's build cache and the
# cloned build tree are build-time inputs, not runtime state. Remove them and
# discard their blocks before Packer publishes the qcow2 child layer.
rm -rf "$source_dir" "$HOME/.cargo/git" "$HOME/.cargo/registry"
apt-get clean
rm -rf /var/lib/apt/lists/*
reclaim_build_space

mv /usr/local/libexec/vm-first-boot \
  /usr/local/libexec/vm-nico-microk8s-first-boot
install -m 0755 /tmp/nico-local-first-boot /usr/local/libexec/vm-first-boot
install -m 0755 /tmp/nico-local-prepare-runtime \
  /usr/local/libexec/vm-nico-local-prepare-runtime
install -m 0755 /tmp/nico-local-unseal-vault \
  /usr/local/libexec/vm-nico-local-unseal-vault
install -m 0644 /tmp/nico-local-vault-unseal.service \
  /etc/systemd/system/vm-nico-local-vault-unseal.service
systemctl enable vm-nico-local-vault-unseal.service
/usr/local/libexec/vm-nico-prepare-certificate-refresh

cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
