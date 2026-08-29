#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -eq 1 && "$1" == - ]] || {
  echo "usage: nico-local-build-pxe-artifacts -" >&2
  exit 2
}

source_root=/usr/share/nico-local/source
asset_root=/usr/share/nico-local/boot-artifacts
source_dir=$source_root
vendor_source=$source_root
artifact_image=${NICO_LOCAL_PXE_ARTIFACT_BUILD_IMAGE:-localhost:32000/nico/nico-local-pxe-artifacts:nico-local}
builder_base_image=${NICO_LOCAL_PXE_BUILDER_BASE_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local}
builder_image=${NICO_LOCAL_PXE_BUILDER_IMAGE:-localhost:32000/nico/nico-local-pxe-builder:nico-local}
artifact_base_image=${NICO_LOCAL_PXE_ARTIFACT_BASE_IMAGE:-$builder_base_image}
mkosi_cache=/var/cache/nico-local-mkosi

for required in \
  "$asset_root/dhcp.network" \
  "$vendor_source/pxe/mkosi/bin/mkosi" \
  "$asset_root/disk-imaging.sh" \
  "$asset_root/Dockerfile" \
  "$asset_root/nico-local-tftpd"; do
  [[ -f "$required" ]] || {
    echo "required guest PXE input is missing: $required" >&2
    exit 1
  }
done

work_dir=$(mktemp -d /var/tmp/nico-local-pxe.XXXXXX)
prep_container=
cleanup() {
  status=$?
  trap - EXIT
  if [[ -n "$prep_container" ]]; then
    docker rm --force "$prep_container" >/dev/null 2>&1 ||
      echo "warning: failed to remove PXE builder container $prep_container" >&2
  fi
  case "$work_dir" in
    /var/tmp/nico-local-pxe.*) rm -rf -- "$work_dir" ;;
    *) echo "refusing unsafe PXE workspace cleanup: $work_dir" >&2 ;;
  esac
  exit "$status"
}
trap cleanup EXIT HUP INT TERM

cat >"$work_dir/dpu-image.vmi"
install -d -m 0755 \
  "$work_dir/dpu-image" \
  "$work_dir/qcow-extra/opt/forge" \
  "$work_dir/qcow-extra/etc/systemd/network" \
  "$work_dir/qcow-output" \
  "$mkosi_cache"
tar -xzf "$work_dir/dpu-image.vmi" -C "$work_dir/dpu-image"
dpu_hash=$(jq -er '.topHash' "$work_dir/dpu-image/manifest.json")
dpu_digest=${dpu_hash#sha256:}
case "$dpu_digest" in
  *[!0-9a-f]*|'') echo "exported DPU image has an invalid top hash: $dpu_hash" >&2; exit 1 ;;
esac
[[ ${#dpu_digest} -eq 64 ]] || {
  echo "exported DPU image has an invalid top hash: $dpu_hash" >&2
  exit 1
}
dpu_layer="$work_dir/dpu-image/layers/$dpu_digest/disk.qcow2"
[[ -s "$dpu_layer" ]] || {
  echo "exported DPU image is missing its top layer: $dpu_layer" >&2
  exit 1
}
printf '%s\n' "$dpu_hash" >"$work_dir/dpu-image/top-hash"
dpu_sha=$(sha256sum "$dpu_layer" | awk '{print $1}')
pxe_dpu_url=${NICO_LOCAL_PXE_DPU_URL:-http://192.168.49.201:8080/public/blobs/internal/dpu-image/layers/$dpu_digest/disk.qcow2}
awk -v image_url="$pxe_dpu_url" -v image_sha="$dpu_sha" '
  $0 == "image_url=NICO_LOCAL_IMAGE_URL" { print "image_url=" image_url; next }
  $0 == "image_sha=NICO_LOCAL_IMAGE_SHA256" { print "image_sha=" image_sha; next }
  { print }
' "$asset_root/disk-imaging.sh" >"$work_dir/qcow-extra/opt/forge/disk_imaging.sh"
chmod 0755 "$work_dir/qcow-extra/opt/forge/disk_imaging.sh"
install -m 0644 "$asset_root/dhcp.network" \
  "$work_dir/qcow-extra/etc/systemd/network/dhcp.network"

if ! docker image inspect "$builder_image" >/dev/null 2>&1 &&
   ! docker pull "$builder_image" >/dev/null 2>&1; then
  docker pull "$builder_base_image"
  prep_container="nico-local-pxe-builder-$$"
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
  docker push "$builder_image"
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
  --entrypoint sh \
  "$builder_image" \
  -ec '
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
install -m 0755 "$asset_root/nico-local-tftpd" "$context_dir/nico-local-tftpd"
install -m 0644 "$work_dir/qcow-output/qcow-imager.efi" \
  "$context_dir/aarch64/qcow-imager.efi"
install -m 0644 "$work_dir/qcow-output/qcow-imager.efi" \
  "$context_dir/aarch64/scout.efi"
mv "$work_dir/dpu-image" "$context_dir/dpu-image"

docker buildx build --platform linux/amd64 --push \
  --build-arg "ARTIFACT_BASE_IMAGE=$artifact_base_image" \
  --build-arg "DPU_IMAGE_SHA256=$dpu_sha" \
  --build-arg "DPU_IMAGE_HASH=$dpu_hash" \
  --file "$asset_root/Dockerfile" \
  --tag "$artifact_image" "$context_dir"

printf '%s\n' "$artifact_image"
