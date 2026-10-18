#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Build the ARM installer UKI and reusable virtual medium inside the BMC image.
set -euo pipefail
[[ $# == 2 ]] || { echo 'usage: build-installer-template.sh ASSETS OUTPUT' >&2; exit 2; }
assets=$(realpath "$1")
output=$(realpath -m "$2")
: "${NICO_REVISION:?set the exact NICo source revision}"
[[ $NICO_REVISION =~ ^[0-9a-f]{40}$ ]] || { echo 'NICo revision must be a full commit SHA' >&2; exit 2; }
tools=${NICO_LOCAL_BUILD_TOOLS:-/tmp}
for input in "$assets/dhcp.network" "$assets/disk-imaging.sh" \
  "$tools/nico-local-firmware-installer" "$tools/nico-local-installer-media"; do
  [[ -s $input ]] || { echo "missing installer build input: $input" >&2; exit 1; }
done
export DEBIAN_FRONTEND=noninteractive
# Install build tools only: systemd-boot would replace the BMC EFI bootloader.
apt-get update
apt-get install -y --no-install-recommends \
  git ca-certificates bubblewrap btrfs-progs cpio debian-archive-keyring debootstrap \
  binutils-aarch64-linux-gnu dosfstools e2fsprogs erofs-utils fakeroot file kmod \
  mtools openssl python3-pefile squashfs-tools systemd-boot-tools systemd-boot-efi \
  systemd-ukify uidmap util-linux xfsprogs xz-utils zstd
if [[ $(uname -m) != aarch64 ]]; then
  apt-get install -y --no-install-recommends qemu-user-static binfmt-support
  update-binfmts --enable qemu-aarch64
fi
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
source_dir=$work/source
git init "$source_dir"
git -C "$source_dir" remote add origin https://github.com/NVIDIA/infra-controller.git
git -C "$source_dir" fetch --depth 1 --no-tags origin "$NICO_REVISION"
[[ $(git -C "$source_dir" rev-parse 'FETCH_HEAD^{commit}') == "$NICO_REVISION" ]] || {
  echo 'fetched NICo revision does not match requested revision' >&2; exit 1;
}
git -C "$source_dir" checkout --detach "$NICO_REVISION"
git -C "$source_dir" -c protocol.version=2 submodule update --init --depth 1 pxe/mkosi
profile=$work/profile
extra=$work/extra
install -d "$profile/mkosi.profiles" "$extra/opt/forge" \
  "$extra/etc/systemd/network" "$extra/etc/cloud/cloud.cfg.d" "$work/output"
cp "$source_dir/pxe/mkosi.conf" "$profile/"
cp -a "$source_dir/pxe/mkosi.profiles/qcow-imager-aarch64" "$profile/mkosi.profiles/"
# This raw-BFB installer does not use QCOW conversion tools.
sed -i '/^[[:space:]]*qemu-utils[[:space:]]*$/d' \
  "$profile/mkosi.profiles/qcow-imager-aarch64/mkosi.conf"
install -m 0755 "$assets/disk-imaging.sh" "$extra/opt/forge/disk_imaging.sh"
install -m 0755 "$tools/nico-local-firmware-installer" "$extra/opt/forge/nico-local-dpf-firmware-installer"
install -m 0644 "$assets/dhcp.network" "$extra/etc/systemd/network/dhcp.network"
printf '%s\n' 'network: {config: disabled}' > "$extra/etc/cloud/cloud.cfg.d/99-disable-network-config.cfg"
"$source_dir/pxe/mkosi/bin/mkosi" --directory="$profile" --tools-tree= \
  --profile qcow-imager-aarch64 --output-dir="$work/output" \
  --package-cache-directory="$work/cache" --package=cloud-init --package=parted \
  --extra-tree="$extra" build
"$tools/nico-local-installer-media" template "$work/output/qcow-imager.efi" "$output"
