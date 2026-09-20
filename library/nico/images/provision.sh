#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

source /tmp/nico-build-defaults
export KUBECONFIG=/home/vm/.kube/config
source_dir=/opt/nico
registry=localhost:32000/nico

case "$(dpkg --print-architecture)" in
  amd64) image_arch=amd64 ;;
  arm64) image_arch=arm64 ;;
  *)
    echo "unsupported NICo control-plane architecture: $(dpkg --print-architecture)" >&2
    exit 1
    ;;
esac

reclaim_build_space() {
  docker system prune --all --force --volumes
  sync
  fstrim --all --verbose
}

cloud-init status --wait
/snap/bin/microk8s status --wait-ready
if [[ "$image_arch" == amd64 ]]; then
  systemctl restart systemd-binfmt.service
  if [[ ! -r /proc/sys/fs/binfmt_misc/qemu-aarch64 ]] ||
     ! grep -Fqx enabled /proc/sys/fs/binfmt_misc/qemu-aarch64; then
    echo "ARM64 binfmt support is unavailable in the NICo image builder" >&2
    echo "  expected registration: /proc/sys/fs/binfmt_misc/qemu-aarch64" >&2
    exit 1
  fi
fi
systemctl enable --now docker.service
/usr/local/libexec/vm-nico-wait-registry

case "$NICO_VERSION" in
  [A-Za-z0-9]*) ;;
  *) echo "NICo version must be a tag name or full lowercase commit SHA" >&2; exit 1 ;;
esac
case "$NICO_VERSION" in
  *[!A-Za-z0-9._-]*|*..*|*.lock|*.)
    echo "NICo version must be a tag name or full lowercase commit SHA" >&2
    exit 1
    ;;
esac
if [[ ${#NICO_VERSION} -gt 128 ]]; then
  echo "NICo version must be a tag name or full lowercase commit SHA" >&2
  exit 1
fi

source_kind=tag
fetch_ref=refs/tags/$NICO_VERSION
if [[ "$NICO_VERSION" =~ ^[0-9a-f]{40}$ ]]; then
  source_kind=commit
  fetch_ref=$NICO_VERSION
fi

rm -rf "$source_dir"
git init "$source_dir"
git -C "$source_dir" remote add origin "$NICO_REPOSITORY"
git -C "$source_dir" fetch --depth 1 --no-tags origin "$fetch_ref"
source_revision=$(git -C "$source_dir" rev-parse 'FETCH_HEAD^{commit}')
if [[ "$source_kind" == commit && "$source_revision" != "$NICO_VERSION" ]]; then
  echo "fetched NICo source revision does not match the pinned commit" >&2
  exit 1
fi
selected_revision=$source_revision
git -C "$source_dir" checkout --detach "$source_revision"
git -C "$source_dir" -c protocol.version=2 submodule update \
  --init --recursive --depth 1

# The pinned NICo source configures the Fluent Bit package repository over
# plain HTTP. Some build environments transparently cache that response and
# can serve a Packages index that no longer matches the repository Release
# metadata. Keep this example's reproducible image build on the authenticated
# HTTPS endpoint until the upstream repository definition is updated.
fluent_bit_list="$source_dir/dev/docker/fluentbit.list"
sed -i \
  's|http://packages\.fluentbit\.io/|https://packages.fluentbit.io/|' \
  "$fluent_bit_list"
grep -Fq 'https://packages.fluentbit.io/' "$fluent_bit_list"

for attempt in {1..3}; do
  if make -C "$source_dir" images-core \
    IMAGE_REGISTRY="$registry" \
    IMAGE_TAG="$NICO_IMAGE_TAG" \
    NICO_ARCHES="$image_arch" \
    VERSION=v0.0.0-vm \
    CI_COMMIT_SHORT_SHA="nico-library-$attempt"; then
    break
  fi
  if [[ "$attempt" -eq 3 ]]; then
    echo "ERROR: failed to build NICo core images after 3 attempts" >&2
    exit 1
  fi
  echo "warning: NICo core image build attempt $attempt failed; retrying" >&2
  sleep $((attempt * 5))
done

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
      DOCKER_ARCHES="$image_arch" \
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
  /tmp/nico-build-dhcp-server /tmp/nico-build-dpf-services \
  /tmp/nico-build-dpu-agent \
  /usr/local/libexec/
install -m 0755 /tmp/nico-local-flint "$source_dir/nico-local-flint"
if [[ "$image_arch" == amd64 ]]; then
  install -m 0755 /tmp/nico-build-x86-pxe /usr/local/libexec/
fi
install -m 0644 /tmp/arm64-services.Dockerfile /usr/local/libexec/arm64-services.Dockerfile

NICO_BUILD_VERSION=v0.0.0-vm \
  /usr/local/libexec/nico-build-arm64 "$source_dir"
if [[ "$image_arch" == amd64 ]]; then
  NICO_BUILD_VERSION=v0.0.0-vm \
    /usr/local/libexec/nico-build-x86-pxe "$source_dir"
  bash /tmp/nico-cleanup-x86-pxe \
    "$source_dir" /usr/share/nico/boot-artifacts/x86_64 /var/cache/nico-x86-pxe
fi
NICO_DHCP_SERVER_BUILD_IMAGE="$registry/forge-dhcp-server:$NICO_IMAGE_TAG" \
  /usr/local/libexec/nico-build-dhcp-server "$source_dir"
NICO_DPU_AGENT_BUILD_IMAGE="$registry/forge-dpu-agent:$NICO_IMAGE_TAG" \
  /usr/local/libexec/nico-build-dpu-agent "$source_dir"
NICO_DPF_BUILD_REGISTRY="$registry" \
NICO_DPF_BUILD_IMAGE_TAG="$NICO_IMAGE_TAG" \
  /usr/local/libexec/nico-build-dpf-services "$source_dir"
# Fail the image build if FMDS lacks its metadata-routing executable.
# Node or pod readiness cannot detect a missing executable in this payload.
# FMDS targets the ARM DPU even when the control-plane builder is x86.
# Kernel routing queries run in the ARM VM payload test: QEMU user-mode
# on an x86 builder does not implement the RTM_GETRULE netlink request.
docker run --rm --platform linux/arm64 --pull=always --network none --cap-drop=ALL --entrypoint /busybox/sh \
  "$registry/carbide-fmds:$NICO_IMAGE_TAG" \
  -ec 'test -x "$(command -v ip)"'
docker buildx build --platform "linux/$image_arch" --push \
  --tag "$registry/nico-unbound:$NICO_IMAGE_TAG" \
  - < /tmp/nico-unbound.Dockerfile

docker pull --platform "linux/$image_arch" quay.io/keycloak/keycloak:24.0
docker tag quay.io/keycloak/keycloak:24.0 "$registry/keycloak:24.0"
docker push "$registry/keycloak:24.0"
docker image rm quay.io/keycloak/keycloak:24.0 "$registry/keycloak:24.0"

source_revision=$(git -C "$source_dir" rev-parse HEAD)
if [[ "$source_revision" != "$selected_revision" ]]; then
  echo "built NICo source revision does not match the selected version" >&2
  exit 1
fi
case "$NICO_IMAGE_TAG" in
  *[!A-Za-z0-9_.-]*|'') echo "NICo image tag is invalid: $NICO_IMAGE_TAG" >&2; exit 1 ;;
esac

install -d -m 0755 /usr/share/nico
printf '%s\n' "$NICO_REPOSITORY" >/usr/share/nico/source-repository
printf '%s\n' "$NICO_VERSION" >/usr/share/nico/source-version
printf '%s\n' "$source_revision" >/usr/share/nico/source-revision
printf '%s\n' "$NICO_IMAGE_TAG" >/usr/share/nico/image-tag
printf '%s\n' "$registry" >/usr/share/nico/image-registry
install -m 0755 \
  "$source_dir/target-arm64-local/aarch64-unknown-linux-gnu/release/forge-scout" \
  /usr/share/nico/forge-scout
if [[ "$image_arch" == amd64 ]]; then
  for artifact in ipxe.efi scout.efi scout.squashfs; do
    test -s "/usr/share/nico/boot-artifacts/x86_64/$artifact"
  done
else
  test ! -e /usr/share/nico/boot-artifacts/x86_64
fi

# Upstream publishes its Core builder into the same registry as the runtime
# payloads. Remove that intermediate only after every image/chart push is done.
bash /tmp/nico-cleanup-build-registry

rm -rf \
  "$source_dir/target" \
  "$source_dir"/target-* \
  "$HOME/.cargo/git" \
  "$HOME/.cargo/registry"
rm -f \
  /tmp/nico-build-dpf-services \
  /tmp/nico-cleanup-build-registry \
  /tmp/nico-cleanup-x86-pxe \
  /tmp/nico-local-flint
apt-get clean
rm -rf /var/lib/apt/lists/*
reclaim_build_space

cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
