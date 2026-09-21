#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -eq 0 ]] || {
  echo "usage: nico-local-build-pxe-artifacts" >&2
  exit 2
}

source_root=/usr/share/nico-local/source
asset_root=/usr/share/nico-local/boot-artifacts
source_dir=$source_root
vendor_source=$source_root
environment_file=${VM_NICO_ENVIRONMENT_FILE:-/etc/vm/environment}
if [[ -f "$environment_file" ]]; then
  set -a
  # shellcheck source=/dev/null
  source "$environment_file"
  set +a
fi
host_arch=${NICO_LOCAL_HOST_ARCH:-$(uname -m)}
case "$host_arch" in
  x86_64)
    image_arch=amd64
    host_imager_profile=qcow-imager
    include_x86_pxe=true
    artifact_description='Source-built x86 Scout and host imager, and ARM DPU imager'
    ;;
  aarch64)
    image_arch=arm64
    host_imager_profile=qcow-imager-aarch64
    include_x86_pxe=false
    artifact_description='Source-built ARM64 Scout, iPXE, NICo host imager, and DPF DPU imager'
    ;;
  *)
    echo "unsupported NICo local host architecture: $host_arch" >&2
    exit 1
    ;;
esac
artifact_image=${NICO_LOCAL_PXE_STATIC_ARTIFACT_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local-pxe-static}
builder_base_image=${NICO_LOCAL_PXE_BUILDER_BASE_IMAGE:-ubuntu:26.04}
builder_image=${NICO_LOCAL_PXE_BUILDER_IMAGE:-nico-local-pxe-builder:nico-local}
artifact_base_image=${NICO_LOCAL_PXE_ARTIFACT_BASE_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local}
mkosi_cache=/var/cache/nico-local-mkosi
qemu_aarch64_binfmt=${NICO_LOCAL_QEMU_AARCH64_BINFMT:-/proc/sys/fs/binfmt_misc/qemu-aarch64}

for required in \
  "$asset_root/dhcp.network" \
  "$asset_root/scout-dhcp.network" \
  "$asset_root/scout-loader-postinst.chroot" \
  "$asset_root/scout-postinst.chroot" \
  "$asset_root/scout-pre.sh" \
  /usr/share/nico/forge-scout \
  "$vendor_source/pxe/mkosi/bin/mkosi" \
  "$asset_root/disk-imaging.sh" \
  "$asset_root/host-disk-imaging.sh" \
  "$asset_root/nico-local-tftpd" \
  /usr/local/libexec/nico-local-oci-append; do
  [[ -f "$required" ]] || {
    echo "required guest PXE input is missing: $required" >&2
    exit 1
  }
done
if [[ "$include_x86_pxe" == true ]]; then
  for artifact in ipxe.efi scout.efi scout.squashfs; do
    [[ -f "$asset_root/x86_64/$artifact" ]] || {
      echo "required guest x86 PXE input is missing: $asset_root/x86_64/$artifact" >&2
      exit 1
    }
  done
fi
if [[ "$host_arch" != aarch64 ]] &&
   { [[ ! -r "$qemu_aarch64_binfmt" ]] ||
     ! grep -Fqx enabled "$qemu_aarch64_binfmt"; }; then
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

build_host_installer=false
if [[ -x "$asset_root/host-firmware-installer" ]]; then
  build_host_installer=true
fi

install -d -m 0755 \
  "$work_dir/qcow-dpu-extra/opt/forge" \
  "$work_dir/qcow-dpu-extra/etc/cloud/cloud.cfg.d" \
  "$work_dir/qcow-dpu-extra/etc/systemd/network" \
  "$work_dir/qcow-output" \
  "$work_dir/scout-output" \
  "$work_dir/scout-source/mkosi.profiles" \
  "$mkosi_cache"
install -m 0755 "$asset_root/disk-imaging.sh" \
  "$work_dir/qcow-dpu-extra/opt/forge/disk_imaging.sh"
if [[ -x "$asset_root/firmware-installer" ]]; then
  install -m 0755 "$asset_root/firmware-installer" \
    "$work_dir/qcow-dpu-extra/opt/forge/nico-local-dpf-firmware-installer"
fi
install -m 0644 "$asset_root/dhcp.network" \
  "$work_dir/qcow-dpu-extra/etc/systemd/network/dhcp.network"
printf '%s\n' 'network: {config: disabled}' \
  >"$work_dir/qcow-dpu-extra/etc/cloud/cloud.cfg.d/99-disable-network-config.cfg"
if [[ "$build_host_installer" == true ]]; then
  install -d -m 0755 \
    "$work_dir/qcow-host-extra/opt/forge" \
    "$work_dir/qcow-host-extra/etc/cloud/cloud.cfg.d" \
    "$work_dir/qcow-host-extra/etc/systemd/network" \
    "$work_dir/host-qcow-output"
  install -m 0755 "$asset_root/host-disk-imaging.sh" \
    "$work_dir/qcow-host-extra/opt/forge/disk_imaging.sh"
  install -m 0755 "$asset_root/host-firmware-installer" \
    "$work_dir/qcow-host-extra/opt/forge/nico-local-host-firmware-installer"
  install -m 0644 "$asset_root/dhcp.network" \
    "$work_dir/qcow-host-extra/etc/systemd/network/dhcp.network"
  printf '%s\n' 'network: {config: disabled}' \
    >"$work_dir/qcow-host-extra/etc/cloud/cloud.cfg.d/99-disable-network-config.cfg"
fi

# Build the real two-stage ARM Scout flow from NICo's pinned source. The
# production Scout profile includes physical NVIDIA GPU enablement that generic
# QEMU cannot exercise, so the copied lab profile replaces only that postinstall
# boundary while retaining NICo's package set, service, loader, and rootfs.
cp -a "$vendor_source/pxe/mkosi.conf" "$work_dir/scout-source/mkosi.conf"
for profile in scout-oss-aarch64 scout-loader-aarch64; do
  cp -a "$vendor_source/pxe/mkosi.profiles/$profile" \
    "$work_dir/scout-source/mkosi.profiles/$profile"
done
scout_profile=$work_dir/scout-source/mkosi.profiles/scout-oss-aarch64
loader_profile=$work_dir/scout-source/mkosi.profiles/scout-loader-aarch64
rm -rf -- "$scout_profile/mkosi.extra/etc/apt"
install -d -m 0755 \
  "$scout_profile/mkosi.extra/etc/systemd/network" \
  "$scout_profile/mkosi.extra/opt/forge" \
  "$loader_profile/mkosi.extra/etc/systemd/network" \
  "$loader_profile/mkosi.extra/opt/forge"
install -m 0644 "$asset_root/scout-dhcp.network" \
  "$scout_profile/mkosi.extra/etc/systemd/network/dhcp.network"
install -m 0644 "$asset_root/scout-dhcp.network" \
  "$loader_profile/mkosi.extra/etc/systemd/network/dhcp.network"
install -m 0755 /usr/share/nico/forge-scout \
  "$scout_profile/mkosi.extra/opt/forge/forge-scout"
install -m 0755 "$asset_root/scout-pre.sh" \
  "$scout_profile/mkosi.extra/opt/forge/forge-scout-pre.sh"
install -m 0755 "$vendor_source/pxe/common_files/forge-scout-network.sh" \
  "$scout_profile/mkosi.extra/opt/forge/forge-scout-network.sh"
install -m 0755 "$asset_root/scout-postinst.chroot" \
  "$scout_profile/mkosi.postinst.chroot"
install -m 0755 "$vendor_source/pxe/common_files/scout-loader-rclocal" \
  "$loader_profile/mkosi.extra/etc/rc.local"
install -m 0755 "$vendor_source/pxe/common_files/forge-scout-network.sh" \
  "$loader_profile/mkosi.extra/opt/forge/forge-scout-network.sh"
install -m 0755 "$asset_root/scout-loader-postinst.chroot" \
  "$loader_profile/mkosi.postinst.chroot"

cp -a "$vendor_source/pxe/ipxe" "$work_dir/ipxe"

builder_ready=false
if docker image inspect "$builder_image" >/dev/null 2>&1 &&
   docker run --rm --entrypoint sh "$builder_image" -ec '
     command -v aarch64-linux-gnu-gcc >/dev/null
     command -v make >/dev/null
     command -v patch >/dev/null
   ' >/dev/null 2>&1; then
  builder_ready=true
fi
if [[ "$builder_ready" == false ]]; then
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
        binutils-aarch64-linux-gnu build-essential dosfstools e2fsprogs \
        erofs-utils fakeroot file gcc-aarch64-linux-gnu kmod liblzma-dev \
        mtools openssl patch python3-pefile \
        qemu-utils squashfs-tools systemd-boot systemd-boot-efi systemd-ukify \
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
  --env NICO_LOCAL_HOST_IMAGER_PROFILE="$host_imager_profile" \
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
    # The builder image already contains mkosi dependencies. A default tools
    # tree also requests x86-only grub-pc-bin, which Ubuntu arm64 cannot install.
    if [ -x /work/qcow-dpu-extra/opt/forge/nico-local-dpf-firmware-installer ]; then
      # The raw-BFB installer needs no QCOW tools. Omit them from the copied
      # package configuration, leaving the upstream host profile unchanged.
      mkdir -p /work/dpu-source/mkosi.profiles
      cp /source/pxe/mkosi.conf /work/dpu-source/
      cp -a /source/pxe/mkosi.profiles/qcow-imager-aarch64 /work/dpu-source/mkosi.profiles/
      sed -i "/^[[:space:]]*qemu-utils[[:space:]]*$/d" \
        /work/dpu-source/mkosi.profiles/qcow-imager-aarch64/mkosi.conf
      set -- --directory=/work/dpu-source
    else
      set -- --package=qemu-block-extra
    fi
    /vendor/pxe/mkosi/bin/mkosi \
      --tools-tree= \
      --profile qcow-imager-aarch64 \
      --output-dir=/work/qcow-output \
      --package-cache-directory=/cache \
      --package=cloud-init \
      --package=parted \
      "$@" \
      --extra-tree=/work/qcow-dpu-extra \
      build
    if [ -x /work/qcow-host-extra/opt/forge/nico-local-host-firmware-installer ]; then
      /vendor/pxe/mkosi/bin/mkosi \
        --tools-tree= \
        --profile "$NICO_LOCAL_HOST_IMAGER_PROFILE" \
        --output-dir=/work/host-qcow-output \
        --package-cache-directory=/cache \
        --package=cloud-init \
        --package=parted \
        --package=qemu-block-extra \
        --extra-tree=/work/qcow-host-extra \
        build
    fi
  '

docker run --rm --privileged \
  --volume "$vendor_source:/vendor:ro" \
  --volume "$work_dir:/work" \
  --volume "$mkosi_cache:/cache" \
  --volume /usr/share/keyrings/ubuntu-archive-keyring.gpg:/usr/share/keyrings/ubuntu-archive-keyring.gpg:ro \
  --volume /usr/share/keyrings/ubuntu-archive-removed-keys.gpg:/usr/share/keyrings/ubuntu-archive-removed-keys.gpg:ro \
  --workdir /work/scout-source \
  --entrypoint sh \
  "$builder_image" \
  -ec '
    /vendor/pxe/mkosi/bin/mkosi \
      -E PKG_VERSION=0.0.0-vm \
      --tools-tree= \
      --profile scout-oss-aarch64 \
      --output-dir=/work/scout-output \
      --package-cache-directory=/cache \
      build
    /vendor/pxe/mkosi/bin/mkosi \
      --tools-tree= \
      --profile scout-loader-aarch64 \
      --output-dir=/work/scout-output \
      --package-cache-directory=/cache \
      build

    cp /work/ipxe/local/*.h /work/ipxe/upstream/src/config/local/
    mlnx_patch=/work/ipxe/local/0001-fix-update-to-allow-iPXE-to-boot-on-BlueField-NICs.patch
    if ! patch --directory=/work/ipxe/upstream --strip=1 --reverse \
      --dry-run --input="$mlnx_patch" >/dev/null; then
      patch --directory=/work/ipxe/upstream --strip=1 --forward \
        --input="$mlnx_patch"
    fi
    make --directory=/work/ipxe/upstream/src -j"$(nproc)" \
      CROSS_COMPILE=aarch64-linux-gnu- \
      bin-arm64-efi/snponly.efi \
      VERSION=nico-local \
      EMBED=/work/ipxe/local/embed.ipxe \
      DEBUG=snp,tls \
      EXTRA_CFLAGS="-Wno-unused-parameter -Wno-unused-variable"
  '

context_dir="$work_dir/context"
install -d -m 0755 \
  "$context_dir/aarch64" \
  "$context_dir/usr/local/bin"
install -m 0755 "$asset_root/nico-local-tftpd" \
  "$context_dir/usr/local/bin/nico-local-tftpd"
if [[ "$build_host_installer" == true ]]; then
  install -d -m 0755 "$context_dir/$host_arch"
  install -m 0644 "$work_dir/host-qcow-output/qcow-imager.efi" \
    "$context_dir/$host_arch/qcow-imager.efi"
  install -m 0644 "$work_dir/qcow-output/qcow-imager.efi" \
    "$context_dir/aarch64/dpu-qcow-imager.efi"
  if [[ "$host_arch" == x86_64 ]]; then
    install -m 0644 "$work_dir/qcow-output/qcow-imager.efi" \
      "$context_dir/aarch64/qcow-imager.efi"
  fi
  # Build the reusable media template here, alongside the static ARM UKI.
  # Request stamping is separate; normal NICo PXE never selects this medium.
  /usr/local/libexec/nico-local-installer-media template \
    "$work_dir/qcow-output/qcow-imager.efi" \
    "$work_dir/dpu-installer-template.img"
  install -m 0644 "$work_dir/dpu-installer-template.img" \
    "$asset_root/dpu-installer-template.img"
  if cmp -s "$context_dir/$host_arch/qcow-imager.efi" \
    "$context_dir/aarch64/dpu-qcow-imager.efi"; then
    echo 'Host and DPU qcow imagers unexpectedly match' >&2
    exit 1
  fi
else
  install -m 0644 "$work_dir/qcow-output/qcow-imager.efi" \
    "$context_dir/aarch64/qcow-imager.efi"
fi
install -m 0644 "$work_dir/ipxe/upstream/src/bin-arm64-efi/snponly.efi" \
  "$context_dir/aarch64/ipxe.efi"
install -m 0644 "$work_dir/scout-output/loader.efi" \
  "$context_dir/aarch64/scout.efi"
install -m 0644 "$work_dir/scout-output/scout.squashfs" \
  "$context_dir/aarch64/scout.squashfs"
if cmp -s "$context_dir/aarch64/qcow-imager.efi" \
  "$context_dir/aarch64/scout.efi"; then
  echo 'ARM64 Scout loader unexpectedly matches the qcow imager' >&2
  exit 1
fi
if [[ "$include_x86_pxe" == true ]]; then
  install -d -m 0755 "$context_dir/x86_64"
  for artifact in ipxe.efi scout.efi scout.squashfs; do
    install -m 0644 "$asset_root/x86_64/$artifact" \
      "$context_dir/x86_64/$artifact"
  done
fi

# The BFB publisher still needs this builder for disk conversion. The lab
# finalizer prunes build images after both publishers have finished.
rm -rf "$mkosi_cache"
sync
fstrim --all --verbose

/usr/local/libexec/nico-local-oci-append \
  --base-image "$artifact_base_image" \
  --target-image "$artifact_image" \
  --architecture "$image_arch" \
  --layer-dir "$context_dir" \
  --label "org.opencontainers.image.title=NICo local static PXE artifacts" \
  --label "org.opencontainers.image.description=$artifact_description"

rm -rf "$work_dir"
work_dir=
sync
fstrim --all --verbose
printf '%s\n' "$artifact_image"
