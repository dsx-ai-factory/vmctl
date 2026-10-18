#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -eq 1 && -d "$1/pxe" ]] || {
  echo "usage: $0 /path/to/infra-controller" >&2
  exit 2
}

source_dir=$(cd -- "$1" && pwd)
builder_image=${NICO_X86_PXE_BUILDER_IMAGE:-nico-x86-pxe-builder:nico-local}
build_version=${NICO_BUILD_VERSION:-v0.0.0-vm}
package_version=${build_version#v}
cache_root=${NICO_X86_PXE_CACHE_ROOT:-/var/cache/nico-x86-pxe}
profile_root=$source_dir/pxe/mkosi.profiles/scout-oss-x86_64/mkosi.extra
static_root=$source_dir/pxe/static/blobs/internal
output_root=/usr/share/nico/boot-artifacts/x86_64

case "$build_version" in
  v?*) ;;
  *) echo "NICO_BUILD_VERSION must begin with v and include a version: $build_version" >&2; exit 2 ;;
esac

[[ $(dpkg --print-architecture) == amd64 ]] || {
  echo "NICo x86 PXE artifacts require an amd64 build host" >&2
  exit 1
}

for required in \
  "$source_dir/Cargo.toml" \
  "$source_dir/dev/docker/Dockerfile.pxe-build-container" \
  "$source_dir/dev/certs/forge_developer_local_only_root_cert_pem" \
  "$source_dir/pxe/Makefile.toml" \
  "$source_dir/pxe/ipxe/upstream/src/Makefile" \
  "$source_dir/pxe/mkosi/bin/mkosi"; do
  [[ -f "$required" ]] || {
    echo "required NICo x86 PXE build input is missing: $required" >&2
    exit 1
  }
done

install -d -m 0755 \
  "$cache_root/cargo" \
  "$cache_root/sccache" \
  "$profile_root/opt/forge"
install -m 0644 \
  "$source_dir/dev/certs/forge_developer_local_only_root_cert_pem" \
  "$profile_root/opt/forge/forge_root.pem"

# Use NICo's source-owned PXE build environment so Scout, its loader, and iPXE
# are all built from the same pinned checkout as the control-plane payloads.
docker build \
  --file "$source_dir/dev/docker/Dockerfile.pxe-build-container" \
  --tag "$builder_image" \
  "$source_dir/dev/docker"

rm -rf -- "$static_root/x86_64"
docker run --rm --privileged \
  --volume "$source_dir:/code" \
  --volume "$cache_root/cargo:/cargo" \
  --volume "$cache_root/sccache:/sccache" \
  --workdir /code \
  --env CARGO_HOME=/cargo \
  --env SCCACHE_DIR=/sccache \
  --env SA_ENABLEMENT=1 \
  --env PKG_VERSION="$package_version" \
  --env VERSION="$build_version" \
  "$builder_image" \
  sh -ceu '
    cargo make --cwd pxe \
      --env PKG_VERSION="$PKG_VERSION" \
      --env SA_ENABLEMENT=1 \
      build-boot-artifacts-x86-host-sa
  '

for artifact in ipxe.efi scout.efi scout.squashfs; do
  [[ -s "$static_root/x86_64/$artifact" ]] || {
    echo "NICo x86 PXE build did not produce $artifact" >&2
    exit 1
  }
done

install -d -m 0755 "$output_root"
for artifact in ipxe.efi scout.efi scout.squashfs; do
  install -m 0644 "$static_root/x86_64/$artifact" "$output_root/$artifact"
done

printf 'NICo x86 Scout PXE artifacts built from source (%s)\n' "$build_version"
