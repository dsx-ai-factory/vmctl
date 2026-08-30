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
pxe_release=${NICO_LOCAL_PXE_RELEASE:-noble}
artifact_base_image=${NICO_LOCAL_PXE_ARTIFACT_BASE_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local}
consume_input=${NICO_LOCAL_PXE_CONSUME_INPUT:-0}
mkosi_cache=/var/cache/nico-local-mkosi
qemu_aarch64_binfmt=${NICO_LOCAL_QEMU_AARCH64_BINFMT:-/proc/sys/fs/binfmt_misc/qemu-aarch64}

case "$pxe_release" in
  *[!a-z0-9.-]*|'')
    echo "NICO_LOCAL_PXE_RELEASE must be a non-empty release name using lowercase letters, digits, dots, or hyphens" >&2
    exit 2
    ;;
esac
case "$consume_input" in
  0|1) ;;
  *)
    echo "NICO_LOCAL_PXE_CONSUME_INPUT must be 0 or 1" >&2
    exit 2
    ;;
esac

for required in \
  "$asset_root/dhcp.network" \
  "$vendor_source/pxe/mkosi/bin/mkosi" \
  "$asset_root/disk-imaging.sh" \
  "$asset_root/unwrap-vendor-uki.py" \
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
chain_dir=$(mktemp -d /dev/shm/nico-local-dpu-chain.XXXXXX)
prep_container=
nbd_device=
dpu_root_mount=
cleanup() {
  status=$?
  trap - EXIT
  if [[ -n "$dpu_root_mount" ]]; then
    umount "$dpu_root_mount" >/dev/null 2>&1 ||
      echo "warning: failed to unmount DPU root from $dpu_root_mount" >&2
  fi
  if [[ -n "$nbd_device" ]]; then
    qemu-nbd --disconnect "$nbd_device" >/dev/null 2>&1 ||
      echo "warning: failed to disconnect DPU image from $nbd_device" >&2
  fi
  if [[ -n "$prep_container" ]]; then
    docker rm --force "$prep_container" >/dev/null 2>&1 ||
      echo "warning: failed to remove PXE builder container $prep_container" >&2
  fi
  if [[ -n "$work_dir" ]]; then
    case "$work_dir" in
      /var/tmp/nico-local-pxe.*)
        rm -rf -- "$work_dir" ||
          echo "warning: failed to remove PXE workspace $work_dir" >&2
        ;;
      *) echo "refusing unsafe PXE workspace cleanup: $work_dir" >&2 ;;
    esac
  fi
  if [[ -n "$chain_dir" ]]; then
    case "$chain_dir" in
      /dev/shm/nico-local-dpu-chain.*)
        rm -rf -- "$chain_dir" ||
          echo "warning: failed to remove DPU chain workspace $chain_dir" >&2
        ;;
      *) echo "refusing unsafe DPU chain cleanup: $chain_dir" >&2 ;;
    esac
  fi
  exit "$status"
}
trap cleanup EXIT HUP INT TERM

if [[ "$1" == - ]]; then
  tar -xzf - -C "$chain_dir"
else
  tar -xzf "$1" -C "$chain_dir"
  if [[ "$consume_input" == 1 ]]; then
    rm -f -- "$1"
    sync
    fstrim --all --verbose
  fi
fi
install -d -m 0755 \
  "$work_dir/qcow-extra/opt/forge" \
  "$work_dir/qcow-extra/etc/systemd/network" \
  "$work_dir/qcow-output" \
  "$mkosi_cache"
dpu_hash=$(jq -er '.topHash' "$chain_dir/manifest.json")
dpu_digest=${dpu_hash#sha256:}
case "$dpu_digest" in
  *[!0-9a-f]*|'') echo "exported DPU image has an invalid top hash: $dpu_hash" >&2; exit 1 ;;
esac
[[ ${#dpu_digest} -eq 64 ]] || {
  echo "exported DPU image has an invalid top hash: $dpu_hash" >&2
  exit 1
}
dpu_layer="$chain_dir/layers/$dpu_digest/disk.qcow2"
[[ -s "$dpu_layer" ]] || {
  echo "exported DPU image is missing its top layer: $dpu_layer" >&2
  exit 1
}
source_virtual_size=$(
  qemu-img info --output=json "$dpu_layer" |
    jq -er '.["virtual-size"]'
)
flattened_dpu="$work_dir/dpu-image-flat.qcow2"
echo "Flattening exported DPU image chain"
qemu-img convert -p -f qcow2 -O qcow2 "$dpu_layer" "$flattened_dpu"
echo "Comparing flattened DPU image with exported chain"
qemu-img compare -p -f qcow2 -F qcow2 "$dpu_layer" "$flattened_dpu"
flattened_info=$(qemu-img info --output=json "$flattened_dpu")
if ! jq -e --argjson expected_size "$source_virtual_size" '
    .format == "qcow2" and
    .["virtual-size"] == $expected_size and
    (has("backing-filename") | not) and
    (has("full-backing-filename") | not)
  ' <<<"$flattened_info" >/dev/null; then
  echo "flattened DPU image is not a standalone QCOW2 with the expected virtual size" >&2
  exit 1
fi

# The exported image can carry latent ext4 metadata errors even when normal
# boots skip a full check. Validate and repair it here with the same Ubuntu
# release as the DPU payload. The Noble PXE environment must only copy bytes.
modprobe nbd max_part=16
for candidate in /dev/nbd{0..15}; do
  [[ -b "$candidate" ]] || continue
  [[ -e "/sys/class/block/${candidate##*/}/pid" ]] && continue
  nbd_device=$candidate
  break
done
[[ -n "$nbd_device" ]] || {
  echo "no free NBD device is available to validate the flattened DPU image" >&2
  exit 1
}
echo "Validating flattened DPU filesystem with payload-compatible tools"
qemu-nbd --connect="$nbd_device" --format=qcow2 "$flattened_dpu"
udevadm settle
dpu_root_partition=$(
  lsblk -nrpo NAME,LABEL "$nbd_device" |
    awk '$2 == "cloudimg-rootfs" { print $1; exit }'
)
[[ -b "$dpu_root_partition" ]] || {
  echo "flattened DPU image has no cloudimg-rootfs partition" >&2
  exit 1
}
set +e
e2fsck -f -y "$dpu_root_partition"
repair_status=$?
set -e
case "$repair_status" in
  0|1) ;;
  *)
    echo "flattened DPU root filesystem repair failed with status $repair_status" >&2
    exit 1
    ;;
esac
e2fsck -f -n "$dpu_root_partition"

# The Noble PXE image cannot safely use its older e2fsprogs against this
# Resolute payload. Carry the payload's own ARM64 checker and matching runtime
# libraries into the EFI image so it can validate the installed bytes.
payload_fsck_dir="$work_dir/qcow-extra/opt/forge/payload-fsck"
payload_fsck_lib_dir="$payload_fsck_dir/lib"
install -d -m 0755 "$payload_fsck_lib_dir" "$work_dir/dpu-root"
mount -o ro "$dpu_root_partition" "$work_dir/dpu-root"
dpu_root_mount="$work_dir/dpu-root"
install -m 0755 "$dpu_root_mount/usr/sbin/e2fsck" \
  "$payload_fsck_dir/e2fsck"
loader_source=
for candidate in \
  "$dpu_root_mount/lib/ld-linux-aarch64.so.1" \
  "$dpu_root_mount/lib64/ld-linux-aarch64.so.1" \
  "$dpu_root_mount/usr/lib/ld-linux-aarch64.so.1"; do
  if [[ -e "$candidate" ]]; then
    loader_source=$(readlink -f "$candidate")
    break
  fi
done
[[ -n "$loader_source" ]] || {
  echo "flattened DPU root has no ARM64 dynamic loader" >&2
  exit 1
}
install -m 0755 "$loader_source" "$payload_fsck_dir/ld-linux-aarch64.so.1"
for library in \
  libc.so.6 \
  libblkid.so.1 \
  libcom_err.so.2 \
  libe2p.so.2 \
  libext2fs.so.2 \
  libuuid.so.1; do
  library_source=
  for library_dir in \
    "$dpu_root_mount/lib/aarch64-linux-gnu" \
    "$dpu_root_mount/usr/lib/aarch64-linux-gnu"; do
    if [[ -e "$library_dir/$library" ]]; then
      library_source=$(readlink -f "$library_dir/$library")
      break
    fi
  done
  [[ -n "$library_source" ]] || {
    echo "flattened DPU root has no payload filesystem library $library" >&2
    exit 1
  }
  install -m 0644 "$library_source" "$payload_fsck_lib_dir/$library"
done
if [[ -f "$dpu_root_mount/etc/e2fsck.conf" ]]; then
  install -m 0644 "$dpu_root_mount/etc/e2fsck.conf" \
    "$payload_fsck_dir/e2fsck.conf"
else
  : >"$payload_fsck_dir/e2fsck.conf"
fi
umount "$dpu_root_mount"
dpu_root_mount=
qemu-nbd --disconnect "$nbd_device"
nbd_device=
E2FSCK_CONFIG="$payload_fsck_dir/e2fsck.conf" \
  "$payload_fsck_dir/ld-linux-aarch64.so.1" \
  --library-path "$payload_fsck_lib_dir" \
  "$payload_fsck_dir/e2fsck" -V
qemu-img check "$flattened_dpu"
dpu_sha=$(sha256sum "$flattened_dpu" | awk '{print $1}')
rm -rf -- "$chain_dir"
chain_dir=
pxe_dpu_url=${NICO_LOCAL_PXE_DPU_URL:-http://192.168.49.201:8080/public/blobs/internal/dpu-image/disk.qcow2}
awk -v image_url="$pxe_dpu_url" -v image_sha="$dpu_sha" '
  $0 == "image_url=NICO_LOCAL_IMAGE_URL" { print "image_url=" image_url; next }
  $0 == "image_sha=NICO_LOCAL_IMAGE_SHA256" { print "image_sha=" image_sha; next }
  { print }
' "$asset_root/disk-imaging.sh" >"$work_dir/qcow-extra/opt/forge/disk_imaging.sh"
chmod 0755 "$work_dir/qcow-extra/opt/forge/disk_imaging.sh"
install -m 0644 "$asset_root/dhcp.network" \
  "$work_dir/qcow-extra/etc/systemd/network/dhcp.network"
install -m 0755 "$asset_root/unwrap-vendor-uki.py" \
  "$work_dir/nico-local-unwrap-vendor-uki.postinst.chroot"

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
  --env NICO_LOCAL_PXE_RELEASE="$pxe_release" \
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
      --release="$NICO_LOCAL_PXE_RELEASE" \
      --kernel-command-line-extra=console=ttyAMA0,115200 \
      --output-dir=/work/qcow-output \
      --package-cache-directory=/cache \
      --package=qemu-block-extra \
      --extra-tree=/work/qcow-extra \
      --postinst-script=/work/nico-local-unwrap-vendor-uki.postinst.chroot \
      build
  '

context_dir="$work_dir/context"
install -d -m 0755 \
  "$context_dir/aarch64" \
  "$context_dir/dpu-image" \
  "$context_dir/usr/local/bin"
install -m 0755 "$asset_root/nico-local-tftpd" \
  "$context_dir/usr/local/bin/nico-local-tftpd"
install -m 0644 "$work_dir/qcow-output/qcow-imager.efi" \
  "$context_dir/aarch64/qcow-imager.efi"
install -m 0644 "$work_dir/qcow-output/qcow-imager.efi" \
  "$context_dir/aarch64/scout.efi"
install -m 0644 "$flattened_dpu" \
  "$context_dir/dpu-image/disk.qcow2"

docker system prune --all --force --volumes
rm -rf "$mkosi_cache"
sync
fstrim --all --verbose

/usr/local/libexec/nico-local-oci-append \
  --base-image "$artifact_base_image" \
  --target-image "$artifact_image" \
  --layer-dir "$context_dir" \
  --label "org.opencontainers.image.title=NICo local fake-DPU PXE artifacts" \
  --label "org.opencontainers.image.description=An ARM lab qcow imager and the behavioral DPU OS" \
  --label "io.vm.nico-local.dpu-image-sha256=$dpu_sha" \
  --label "io.vm.nico-local.dpu-image-hash=$dpu_hash"

rm -rf "$work_dir"
work_dir=
sync
fstrim --all --verbose
printf '%s\n' "$artifact_image"
