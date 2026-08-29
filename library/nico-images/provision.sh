#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

source /tmp/nico-build-defaults
export KUBECONFIG=/home/vm/.kube/config
source_dir=/opt/nico
registry=localhost:32000/nico

reclaim_build_space() {
  docker system prune --all --force --volumes
  sync
  fstrim --all --verbose
}

cloud-init status --wait
/snap/bin/microk8s status --wait-ready
systemctl enable --now docker.service
/usr/local/libexec/vm-nico-wait-registry

rm -rf "$source_dir"
git clone --depth 1 --branch "$NICO_BRANCH" --recurse-submodules \
  --shallow-submodules "$NICO_REPOSITORY" "$source_dir"

make -C "$source_dir" images-core \
  IMAGE_REGISTRY="$registry" \
  IMAGE_TAG="$NICO_IMAGE_TAG" \
  NICO_ARCHES=amd64 \
  VERSION=v0.0.0-vm \
  CI_COMMIT_SHORT_SHA=nico-library

docker buildx imagetools create \
  --tag "$registry/nvmetal-carbide:$NICO_IMAGE_TAG" \
  "$registry/nico:$NICO_IMAGE_TAG"
reclaim_build_space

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

install -m 0755 /tmp/nico-build-arm64 \
  /tmp/nico-build-dhcp-server /tmp/nico-build-dpu-agent /usr/local/libexec/
install -m 0644 /tmp/arm64-services.Dockerfile /usr/local/libexec/arm64-services.Dockerfile
install -d -m 0755 /usr/local/libexec/nico-bmc-mock
install -m 0755 /tmp/nico-bmc-mock-build \
  /usr/local/libexec/nico-bmc-mock/build.sh
install -m 0644 /tmp/nico-bmc-mock-source.env \
  /usr/local/libexec/nico-bmc-mock/source.env
install -m 0644 /tmp/nico-bmc-mock-configurable-dpu-firmware.patch \
  /usr/local/libexec/nico-bmc-mock/configurable-dpu-firmware.patch

NICO_BUILD_VERSION=v0.0.0-vm \
  /usr/local/libexec/nico-build-arm64 "$source_dir"
/usr/local/libexec/nico-bmc-mock/build.sh \
  "$registry/bmc-mock:$NICO_IMAGE_TAG"
NICO_DHCP_SERVER_BUILD_IMAGE="$registry/forge-dhcp-server:$NICO_IMAGE_TAG" \
  /usr/local/libexec/nico-build-dhcp-server "$source_dir"
NICO_DPU_AGENT_BUILD_IMAGE="$registry/forge-dpu-agent:$NICO_IMAGE_TAG" \
  /usr/local/libexec/nico-build-dpu-agent "$source_dir"
docker buildx build --platform linux/amd64 --push \
  --tag "$registry/nico-unbound:$NICO_IMAGE_TAG" \
  - < /tmp/nico-unbound.Dockerfile

docker pull --platform linux/amd64 quay.io/keycloak/keycloak:24.0
docker tag quay.io/keycloak/keycloak:24.0 "$registry/keycloak:24.0"
docker push "$registry/keycloak:24.0"
docker image rm quay.io/keycloak/keycloak:24.0 "$registry/keycloak:24.0"

head_ref=$(sed -n 's/^ref: //p' "$source_dir/.git/HEAD")
test -n "$head_ref"
source_revision=$(cat "$source_dir/.git/$head_ref")
case "$source_revision" in
  *[!0-9a-f]*|'') echo "cloned NICo source revision is invalid: $source_revision" >&2; exit 1 ;;
esac
if [[ ${#source_revision} -ne 40 ]]; then
  echo "cloned NICo source revision is not a full commit ID: $source_revision" >&2
  exit 1
fi
case "$NICO_IMAGE_TAG" in
  *[!A-Za-z0-9_.-]*|'') echo "NICo image tag is invalid: $NICO_IMAGE_TAG" >&2; exit 1 ;;
esac

install -d -m 0755 /usr/share/nico
printf '%s\n' "$NICO_REPOSITORY" >/usr/share/nico/source-repository
printf '%s\n' "$source_revision" >/usr/share/nico/source-revision
printf '%s\n' "$NICO_IMAGE_TAG" >/usr/share/nico/image-tag
printf '%s\n' "$registry" >/usr/share/nico/image-registry
install -m 0755 \
  "$source_dir/target-arm64-local/aarch64-unknown-linux-gnu/release/forge-scout" \
  /usr/share/nico/forge-scout

rm -rf \
  "$source_dir/target" \
  "$source_dir"/target-* \
  "$HOME/.cargo/git" \
  "$HOME/.cargo/registry"
apt-get clean
rm -rf /var/lib/apt/lists/*
reclaim_build_space

cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
