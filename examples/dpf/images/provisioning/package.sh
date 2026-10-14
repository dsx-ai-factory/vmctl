#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
cloud-init status --wait
apt-get update
apt-get install -y --no-install-recommends docker.io git jq bubblewrap btrfs-progs \
  cpio debootstrap dosfstools e2fsprogs erofs-utils fakeroot file kmod mtools \
  openssl python3-pefile squashfs-tools systemd-boot systemd-boot-efi \
  systemd-ukify uidmap util-linux xfsprogs xz-utils zstd
systemctl start docker
install -d /var/tmp/dpf-artifacts /var/tmp/bfb-builder
cat >/var/tmp/bfb-builder/Dockerfile <<'DOCKER'
FROM ubuntu:26.04
RUN apt-get update && apt-get install -y --no-install-recommends qemu-utils && rm -rf /var/lib/apt/lists/*
DOCKER
docker build -t dpf-bfb-builder /var/tmp/bfb-builder
cat >/tmp/collect-bfb <<'COLLECT'
#!/usr/bin/env bash
set -euo pipefail
while (( $# )); do
  if [[ $1 == --layer-dir ]]; then layer=$2; break; fi
  shift
done
: "${layer:?Missing artifact layer directory}"
shopt -s nullglob
files=("$layer"/dpu-image/layers/*/disk.bfb)
[[ ${#files[@]} == 1 ]] || { echo 'Expected one BFB artifact.' >&2; exit 1; }
install -m 0644 "${files[0]}" /var/tmp/dpf-artifacts/dpu.bfb
COLLECT
chmod 755 /tmp/collect-bfb /tmp/installer-media
NICO_LOCAL_OCI_APPEND=/tmp/collect-bfb \
NICO_LOCAL_INSTALLER_MEDIA=/tmp/installer-media \
NICO_LOCAL_PXE_BUILDER_IMAGE=dpf-bfb-builder \
NICO_LOCAL_DPU_IMAGE_AS_BFB=true \
  bash /tmp/publish-dpu-image.sh /var/tmp/dpu.vmi

# Use the same pinned upstream installer profile and repository firmware helper
# as the shared NICo recipe. This packages media; it does not modify the DPU OS.
revision=$(cat /tmp/nico-revision)
[[ $revision =~ ^[0-9a-f]{40}$ ]] || { echo 'Invalid NICo revision.' >&2; exit 1; }
source_dir=/var/tmp/infra-controller
git init "$source_dir"
git -C "$source_dir" remote add origin https://github.com/NVIDIA/infra-controller.git
git -C "$source_dir" fetch --depth 1 origin "$revision"
git -C "$source_dir" checkout --detach FETCH_HEAD
git -C "$source_dir" submodule update --init --depth 1 pxe/mkosi
work=/var/tmp/dpf-installer
install -d "$work/source/mkosi.profiles" "$work/extra/opt/forge" \
  "$work/extra/etc/systemd/network" "$work/extra/etc/cloud/cloud.cfg.d"
cp "$source_dir/pxe/mkosi.conf" "$work/source/"
cp -a "$source_dir/pxe/mkosi.profiles/qcow-imager-aarch64" "$work/source/mkosi.profiles/"
sed -i '/^[[:space:]]*qemu-utils[[:space:]]*$/d' "$work/source/mkosi.profiles/qcow-imager-aarch64/mkosi.conf"
install -m 0755 /tmp/firmware-installer "$work/extra/opt/forge/nico-local-dpf-firmware-installer"
install -m 0755 /tmp/disk-imaging.sh "$work/extra/opt/forge/disk_imaging.sh"
install -m 0644 /tmp/dhcp.network "$work/extra/etc/systemd/network/dhcp.network"
printf '%s\n' 'network: {config: disabled}' >"$work/extra/etc/cloud/cloud.cfg.d/99-disable-network-config.cfg"
"$source_dir/pxe/mkosi/bin/mkosi" --tools-tree= --profile qcow-imager-aarch64 \
  --directory="$work/source" --output-dir="$work/output" \
  --package-cache-directory=/var/cache/dpf-mkosi --package=cloud-init \
  --package=parted --extra-tree="$work/extra" build
/tmp/installer-media template "$work/output/qcow-imager.efi" \
  /var/tmp/dpf-artifacts/dpu-installer-template.img
chmod 644 /var/tmp/dpf-artifacts/*
