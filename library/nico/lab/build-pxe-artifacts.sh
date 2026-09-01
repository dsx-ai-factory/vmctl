#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -eq 1 && ( "$1" == - || -f "$1" ) ]] || {
  echo "usage: nico-local-build-pxe-artifacts {-|DPU_IMAGE.vmi}" >&2
  exit 2
}

source_root=/usr/share/nico-local/source
asset_root=/usr/share/nico-local/boot-artifacts
source_dir=$source_root
vendor_source=$source_root
artifact_image=${NICO_LOCAL_PXE_ARTIFACT_BUILD_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts}
builder_base_image=${NICO_LOCAL_PXE_BUILDER_BASE_IMAGE:-ubuntu:26.04}
builder_image=${NICO_LOCAL_PXE_BUILDER_IMAGE:-nico-local-pxe-builder:nico-local}
artifact_base_image=${NICO_LOCAL_PXE_ARTIFACT_BASE_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local}
mkosi_cache=/var/cache/nico-local-mkosi
qemu_aarch64_binfmt=${NICO_LOCAL_QEMU_AARCH64_BINFMT:-/proc/sys/fs/binfmt_misc/qemu-aarch64}

for required in \
  "$asset_root/dhcp.network" \
  "$asset_root/x86_64/ipxe.efi" \
  "$asset_root/x86_64/scout.efi" \
  "$asset_root/x86_64/scout.squashfs" \
  "$vendor_source/pxe/mkosi/bin/mkosi" \
  "$asset_root/disk-imaging.sh" \
  "$asset_root/nico-local-tftpd" \
  /usr/local/libexec/nico-local-oci-append; do
  [[ -f "$required" ]] || {
    echo "required guest PXE input is missing: $required" >&2
    exit 1
  }
done
if [[ ! -r "$qemu_aarch64_binfmt" ]] ||
   ! grep -Fqx enabled "$qemu_aarch64_binfmt"; then
  echo "ARM64 binfmt support is unavailable in the control-plane VM" >&2
  echo "  expected registration: $qemu_aarch64_binfmt" >&2
  exit 1
fi

work_dir=$(mktemp -d /var/tmp/nico-local-pxe.XXXXXX)
prep_container=
cleanup() {
  status=$?
  trap - EXIT
  if [[ -n "$prep_container" ]]; then
    docker rm --force "$prep_container" >/dev/null 2>&1 ||
      echo "warning: failed to remove PXE builder container $prep_container" >&2
  fi
  if [[ -n "$work_dir" ]]; then
    case "$work_dir" in
      /var/tmp/nico-local-pxe.*) rm -rf -- "$work_dir" ;;
      *) echo "refusing unsafe PXE workspace cleanup: $work_dir" >&2 ;;
    esac
  fi
  exit "$status"
}
trap cleanup EXIT HUP INT TERM

if [[ "$1" == - ]]; then
  cat >"$work_dir/dpu-image.vmi"
else
  install -m 0600 -- "$1" "$work_dir/dpu-image.vmi"
fi
install -d -m 0755 \
  "$work_dir/dpu-image" \
  "$work_dir/qcow-extra/opt/forge" \
  "$work_dir/qcow-extra/etc/cloud/cloud.cfg.d" \
  "$work_dir/qcow-extra/etc/systemd/network" \
  "$work_dir/qcow-extra/etc/systemd/system/disk-imaging.service.d" \
  "$work_dir/qcow-extra/etc/systemd/system-preset" \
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
pxe_dpu_path=public/blobs/internal/dpu-image/layers/$dpu_digest/disk.qcow2
awk -v image_path="$pxe_dpu_path" -v image_sha="$dpu_sha" '
  $0 == "image_path=NICO_LOCAL_IMAGE_PATH" { print "image_path=" image_path; next }
  $0 == "image_sha=NICO_LOCAL_IMAGE_SHA256" { print "image_sha=" image_sha; next }
  { print }
' "$asset_root/disk-imaging.sh" >"$work_dir/qcow-extra/opt/forge/disk_imaging.sh"
chmod 0755 "$work_dir/qcow-extra/opt/forge/disk_imaging.sh"
install -m 0644 "$asset_root/dhcp.network" \
  "$work_dir/qcow-extra/etc/systemd/network/dhcp.network"
printf '%s\n' 'network: {config: disabled}' \
  >"$work_dir/qcow-extra/etc/cloud/cloud.cfg.d/99-disable-network-config.cfg"
cat >"$work_dir/qcow-extra/etc/systemd/system/disk-imaging.service.d/10-cloud-init.conf" <<'EOF'
[Unit]
Wants=cloud-final.service
After=cloud-final.service
EOF
printf '%s\n' 'enable disk-imaging.service' \
  >"$work_dir/qcow-extra/etc/systemd/system-preset/00-nico-local-disk-imaging.preset"

if ! docker image inspect "$builder_image" >/dev/null 2>&1; then
  if [[ -n ${NICO_LOCAL_PXE_BUILDER_IMAGE:-} ]] &&
     docker pull "$builder_image" >/dev/null 2>&1; then
    :
  else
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
    docker rm "$prep_container" >/dev/null
    prep_container=
  fi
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
      --package=cloud-init \
      --package=qemu-block-extra \
      --extra-tree=/work/qcow-extra \
      build
  '

context_dir="$work_dir/context"
install -d -m 0755 \
  "$context_dir/aarch64" \
  "$context_dir/x86_64" \
  "$context_dir/usr/local/bin"
install -m 0755 "$asset_root/nico-local-tftpd" \
  "$context_dir/usr/local/bin/nico-local-tftpd"
install -m 0644 "$work_dir/qcow-output/qcow-imager.efi" \
  "$context_dir/aarch64/qcow-imager.efi"
install -m 0644 "$work_dir/qcow-output/qcow-imager.efi" \
  "$context_dir/aarch64/scout.efi"
for artifact in ipxe.efi scout.efi scout.squashfs; do
  install -m 0644 "$asset_root/x86_64/$artifact" \
    "$context_dir/x86_64/$artifact"
done
mv "$work_dir/dpu-image" "$context_dir/dpu-image"

docker system prune --all --force --volumes
rm -rf "$mkosi_cache"
sync
fstrim --all --verbose

/usr/local/libexec/nico-local-oci-append \
  --base-image "$artifact_base_image" \
  --target-image "$artifact_image" \
  --layer-dir "$context_dir" \
  --label "org.opencontainers.image.title=NICo local host and DPU PXE artifacts" \
  --label "org.opencontainers.image.description=The source-built x86 Scout bundle, ARM lab qcow imager, and behavioral DPU OS" \
  --label "io.vm.nico-local.dpu-image-sha256=$dpu_sha" \
  --label "io.vm.nico-local.dpu-image-hash=$dpu_hash"

rm -rf "$work_dir"
work_dir=
sync
fstrim --all --verbose
printf '%s\n' "$artifact_image"
