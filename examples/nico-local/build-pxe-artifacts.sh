#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

if [ "$#" -ne 1 ]; then
  echo "usage: $0 /path/to/infra-controller" >&2
  exit 2
fi

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
source_dir=$(CDPATH= cd -- "$1" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
vendor_source=${NICO_LOCAL_PXE_VENDOR_SOURCE:-$source_dir}
dpu_image=${NICO_LOCAL_DPU_OS_PATH:-$example_dir/dpu/output/dpu/dpu.qcow2}
artifact_image=${NICO_LOCAL_PXE_ARTIFACT_BUILD_IMAGE:-localhost:5000/nico/nico-local-pxe-artifacts:nico-local}
builder_base_image=${NICO_LOCAL_PXE_BUILDER_BASE_IMAGE:-localhost:5000/nico/nvmetal-carbide:dns-bringup-local-20260818}
builder_image=${NICO_LOCAL_PXE_BUILDER_IMAGE:-nico-local-pxe-builder:nico-local}
artifact_base_image=${NICO_LOCAL_PXE_ARTIFACT_BASE_IMAGE:-$builder_base_image}
pxe_dpu_url=${NICO_LOCAL_PXE_DPU_URL:-http://192.168.49.201:8080/public/blobs/internal/aarch64/nico-local-dpu.qcow2}
mkosi_cache=${NICO_LOCAL_MKOSI_CACHE:-/var/tmp/nico-local-mkosi-cache-$(id -u)}

if [ ! -f "$vendor_source/pxe/ipxe/upstream/src/Makefile" ] ||
   [ ! -f "$vendor_source/pxe/mkosi/bin/mkosi" ]; then
  sibling_source=$(CDPATH= cd -- "$source_dir/.." && pwd)/infra-controller
  if [ -f "$sibling_source/pxe/ipxe/upstream/src/Makefile" ] &&
     [ -f "$sibling_source/pxe/mkosi/bin/mkosi" ]; then
    vendor_source=$sibling_source
    echo "using populated PXE vendor trees from $vendor_source"
  fi
fi

for required in \
  "$example_dir/boot-artifacts/arm64.ipxe" \
  "$example_dir/boot-artifacts/dhcp.network" \
  "$source_dir/pxe/ipxe/local/settings.h" \
  "$source_dir/pxe/ipxe/local/general.h" \
  "$source_dir/pxe/ipxe/local/branding.h" \
  "$source_dir/pxe/ipxe/local/0001-efi-Add-TPM-measurement-API-via-TCG-v1-and-TCG-v2-EF.patch" \
  "$source_dir/pxe/ipxe/local/0003-efi-prevent-load-image-watchdog-timeout.patch" \
  "$vendor_source/pxe/ipxe/upstream/src/Makefile" \
  "$vendor_source/pxe/mkosi/bin/mkosi" \
  "$example_dir/boot-artifacts/disk-imaging.sh" \
  "$example_dir/boot-artifacts/nico-local-disk-imaging.service" \
  "$dpu_image"; do
  [ -f "$required" ] || {
    echo "required PXE input is missing: $required" >&2
    exit 1
  }
done

work_dir=$(mktemp -d -p /tmp nico-local-pxe.XXXXXX)
prep_container=
cleanup() {
  if [ -n "$prep_container" ]; then
    docker rm -f "$prep_container" >/dev/null 2>&1 || true
  fi
  rm -rf -- "$work_dir"
}
trap cleanup EXIT

ipxe_dir="$work_dir/ipxe"
install -d -m 0755 "$ipxe_dir"
cp -a "$vendor_source/pxe/ipxe/upstream/." "$ipxe_dir/"
cp "$source_dir"/pxe/ipxe/local/*.h "$ipxe_dir/src/config/local/"
for patch_file in \
  "$source_dir/pxe/ipxe/local/0001-efi-Add-TPM-measurement-API-via-TCG-v1-and-TCG-v2-EF.patch" \
  "$source_dir/pxe/ipxe/local/0003-efi-prevent-load-image-watchdog-timeout.patch"; do
  if patch --dry-run --reverse --forward -p1 -d "$ipxe_dir" -i "$patch_file" >/dev/null 2>&1; then
    continue
  fi
  patch --forward -p1 -d "$ipxe_dir" -i "$patch_file"
done

jobs=$(getconf _NPROCESSORS_ONLN 2>/dev/null || printf '2\n')
make -C "$ipxe_dir/src" -j "$jobs" \
  bin-arm64-efi/ipxe.efi \
  CROSS_COMPILE=aarch64-linux-gnu- \
  VERSION=nico-local \
  EMBED="$example_dir/boot-artifacts/arm64.ipxe" \
  DEBUG=tls

dpu_sha=$(sha256sum "$dpu_image" | awk '{print $1}')
install -d -m 0755 \
  "$work_dir/qcow-extra/opt/forge" \
  "$work_dir/qcow-extra/etc/systemd/network" \
  "$work_dir/qcow-extra/etc/systemd/system/multi-user.target.wants" \
  "$work_dir/qcow-output" \
  "$mkosi_cache"
awk -v image_url="$pxe_dpu_url" -v image_sha="$dpu_sha" '
  $0 == "image_url=NICO_LOCAL_IMAGE_URL" { print "image_url=" image_url; next }
  $0 == "image_sha=NICO_LOCAL_IMAGE_SHA256" { print "image_sha=" image_sha; next }
  { print }
' "$example_dir/boot-artifacts/disk-imaging.sh" >"$work_dir/qcow-extra/opt/forge/disk_imaging.sh"
chmod 0755 "$work_dir/qcow-extra/opt/forge/disk_imaging.sh"
install -m 0644 "$example_dir/boot-artifacts/dhcp.network" \
  "$work_dir/qcow-extra/etc/systemd/network/dhcp.network"
install -m 0644 \
  "$example_dir/boot-artifacts/nico-local-disk-imaging.service" \
  "$work_dir/qcow-extra/etc/systemd/system/nico-local-disk-imaging.service"
ln -s ../nico-local-disk-imaging.service \
  "$work_dir/qcow-extra/etc/systemd/system/multi-user.target.wants/nico-local-disk-imaging.service"

if ! docker image inspect "$builder_image" >/dev/null 2>&1; then
  prep_container="nico-local-pxe-builder-$(id -u)-$$"
  docker create --name "$prep_container" --entrypoint sh "$builder_base_image" -ec '
    apt-get update
    DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      bubblewrap btrfs-progs cpio debian-archive-keyring debootstrap \
      dosfstools e2fsprogs erofs-utils fakeroot file mtools python3-pefile \
      qemu-utils squashfs-tools systemd-boot systemd-boot-efi \
      uidmap util-linux xfsprogs xz-utils zstd
    rm -rf /var/lib/apt/lists/*
  ' >/dev/null
  docker start --attach "$prep_container"
  docker commit "$prep_container" "$builder_image" >/dev/null
  docker rm "$prep_container" >/dev/null
  prep_container=
fi

docker run --rm --privileged \
  --volume "$source_dir:/source:ro" \
  --volume "$vendor_source:/vendor:ro" \
  --volume "$work_dir:/work" \
  --volume "$mkosi_cache:/cache" \
  --volume /usr/share/keyrings/ubuntu-archive-keyring.gpg:/usr/share/keyrings/ubuntu-archive-keyring.gpg:ro \
  --volume /usr/share/keyrings/ubuntu-archive-removed-keys.gpg:/usr/share/keyrings/ubuntu-archive-removed-keys.gpg:ro \
  --workdir /source/pxe \
  --env "HOST_UID=$(id -u)" \
  --env "HOST_GID=$(id -g)" \
  --entrypoint sh \
  "$builder_image" \
  -ec '
    trap '\''chown -R "$HOST_UID:$HOST_GID" /work /cache 2>/dev/null || true'\'' EXIT
    /vendor/pxe/mkosi/bin/mkosi \
      --profile qcow-imager-aarch64 \
      --output-dir=/work/qcow-output \
      --package-cache-directory=/cache \
      --package=qemu-block-extra \
      --extra-tree=/work/qcow-extra \
      build
  '

context_dir="$work_dir/context"
install -d -m 0755 "$context_dir/aarch64"
(CDPATH= cd -- "$repo_root" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -o "$context_dir/nico-local-tftpd" \
  ./examples/nico-local/cmd/nico-local-tftpd)
install -m 0644 \
  "$ipxe_dir/src/bin-arm64-efi/ipxe.efi" \
  "$context_dir/aarch64/ipxe.efi"
install -m 0644 "$work_dir/qcow-output/qcow-imager.efi" \
  "$context_dir/aarch64/qcow-imager.efi"
install -m 0644 "$work_dir/qcow-output/qcow-imager.efi" \
  "$context_dir/aarch64/scout.efi"
install -m 0644 "$dpu_image" "$context_dir/aarch64/nico-local-dpu.qcow2"

docker buildx build --platform linux/amd64 --push \
  --build-arg "ARTIFACT_BASE_IMAGE=$artifact_base_image" \
  --build-arg "DPU_IMAGE_SHA256=$dpu_sha" \
  --file "$example_dir/boot-artifacts/Dockerfile" \
  --tag "$artifact_image" "$context_dir"

trap - EXIT
cleanup
printf '%s\n' "$artifact_image"
