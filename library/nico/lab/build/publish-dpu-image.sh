#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -ge 1 && "$#" -le 2 && ( "$1" == - || -f "$1" ) ]] || {
  echo "usage: nico-local-publish-dpu-image {-|DPU_IMAGE.vmi} [HOST_IMAGE.vmi]" >&2
  exit 2
}
[[ "$#" -ne 2 || -f "$2" ]] || {
  echo "host image archive is unavailable: $2" >&2
  exit 2
}

artifact_base_image=${NICO_LOCAL_PXE_STATIC_ARTIFACT_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local-pxe-static}
artifact_image=${NICO_LOCAL_PXE_ARTIFACT_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts}
publisher=${NICO_LOCAL_OCI_APPEND:-/usr/local/libexec/nico-local-oci-append}
installer_media=${NICO_LOCAL_INSTALLER_MEDIA:-/usr/local/libexec/nico-local-installer-media}
builder_image=${NICO_LOCAL_PXE_BUILDER_IMAGE:-nico-local-pxe-builder:nico-local}
dpu_image_as_bfb=${NICO_LOCAL_DPU_IMAGE_AS_BFB:-false}
metadata_root=${NICO_LOCAL_INSTALL_IMAGE_METADATA_ROOT:-/usr/share/nico-local/install-images}

case "$dpu_image_as_bfb" in
  true|false) ;;
  *)
    echo "NICO_LOCAL_DPU_IMAGE_AS_BFB must be true or false" >&2
    exit 2
    ;;
esac

[[ -x "$publisher" ]] || {
  echo "NICo-local OCI publisher is unavailable: $publisher" >&2
  exit 1
}

work_dir=$(mktemp -d /var/tmp/nico-local-install-images.XXXXXX)
cleanup() {
  status=$?
  trap - EXIT
  case "$work_dir" in
    /var/tmp/nico-local-install-images.*) rm -rf -- "$work_dir" ;;
    *) echo "refusing unsafe install-image workspace cleanup: $work_dir" >&2 ;;
  esac
  exit "$status"
}
trap cleanup EXIT HUP INT TERM

layer_dir=$work_dir/layer
install -d -m 0755 "$layer_dir"

write_dpf_software_inventory() {
  inventory_path=$1
  # DPF reads this printable inventory from the BFB before accepting it.
  printf '\n%s\n' \
    '{' \
    '  "//": "This JSON represents a Redfish Software Inventory collection containing multiple software components.",' \
    '  "@odata.type": "#SoftwareInventoryCollection.SoftwareInventoryCollection",' \
    '  "@odata.id": "/redfish/v1/UpdateService/SoftwareInventory",' \
    '  "Name": "NICo local DPU image",' \
    '  "Members": [' \
    '    {' \
    '      "@odata.id": "/redfish/v1/UpdateService/SoftwareInventory/1",' \
    '      "Id": "1",' \
    '      "Name": "BF3_BSP",' \
    '      "Version": "4.13.2",' \
    '      "SoftwareId": "nico-local-dpu.raw"' \
    '    },' \
    '    {' \
    '      "@odata.id": "/redfish/v1/UpdateService/SoftwareInventory/2",' \
    '      "Id": "2",' \
    '      "Name": "BF3_ATF",' \
    '      "Version": "2.10.0",' \
    '      "SoftwareId": "nico-local-dpu.raw"' \
    '    },' \
    '    {' \
    '      "@odata.id": "/redfish/v1/UpdateService/SoftwareInventory/3",' \
    '      "Id": "3",' \
    '      "Name": "BF3_UEFI",' \
    '      "Version": "4.13.2-12-g943a91640d",' \
    '      "SoftwareId": "nico-local-dpu.raw"' \
    '    },' \
    '    {' \
    '      "@odata.id": "/redfish/v1/UpdateService/SoftwareInventory/4",' \
    '      "Id": "4",' \
    '      "Name": "DOCA",' \
    '      "Version": "3.4.1000",' \
    '      "SoftwareId": "nico-local-dpu.raw"' \
    '    }' \
    '  ],' \
    '  "Members@odata.count": 4' \
    '}' >"$inventory_path"
}

prepare_image() {
  archive=$1
  name=$2
  image_dir=$layer_dir/$name
  install -d -m 0755 "$image_dir"
  if [[ "$archive" == - ]]; then
    tar -xzf - -C "$image_dir"
  else
    tar -xzf "$archive" -C "$image_dir"
  fi

  image_hash=$(jq -er '.topHash' "$image_dir/manifest.json")
  image_digest=${image_hash#sha256:}
  case "$image_digest" in
    *[!0-9a-f]*|'') echo "exported $name has an invalid top hash: $image_hash" >&2; return 1 ;;
  esac
  [[ ${#image_digest} -eq 64 ]] || {
    echo "exported $name has an invalid top hash: $image_hash" >&2
    return 1
  }
  image_layer=$image_dir/layers/$image_digest/disk.qcow2
  [[ -s "$image_layer" ]] || {
    echo "exported $name is missing its top layer: $image_layer" >&2
    return 1
  }
  if [[ "$name" == dpu-image && "$dpu_image_as_bfb" == true ]]; then
    # This runs inside the vm-managed lab image build, not on the target DPU.
    # Ship a compressed raw-disk tar and integrity metadata; the Go installer
    # stream-decompresses it without QEMU or a temporary image on the DPU.
    raw_image=$work_dir/dpu.raw
    inventory=$work_dir/software-inventory.json
    docker run --rm --network none \
      --volume "$image_dir:/image:ro" --volume "$work_dir:/work" \
      --entrypoint qemu-img "$builder_image" \
      convert -f qcow2 -O raw "/image/layers/$image_digest/disk.qcow2" /work/dpu.raw
    write_dpf_software_inventory "$inventory"
    bfb=$image_dir/layers/$image_digest/disk.bfb
    "$installer_media" bfb "$raw_image" "$inventory" "$bfb"
    rm -- "$image_layer" "$raw_image"
    image_layer=$bfb
  fi
  image_sha=$(sha256sum "$image_layer" | awk '{print $1}')
  printf '%s\n' "$image_hash" >"$image_dir/top-hash"
  printf '%s\n' "$image_sha" >"$image_dir/layer-sha256"
}

# Keep preparation outside command substitution: Bash otherwise disables
# errexit inside it and can continue publishing after conversion fails.
prepare_image "$1" dpu-image
dpu_sha=$image_sha
if [[ "$dpu_image_as_bfb" == true ]]; then
  dpu_dir=$metadata_root/dpu
  install -d -m 0755 "$dpu_dir"
  install -m 0644 "$layer_dir/dpu-image/top-hash" "$dpu_dir/top-hash"
  install -m 0644 \
    "$layer_dir/dpu-image/layer-sha256" "$dpu_dir/layer-sha256"
fi
host_sha=
if [[ "$#" -eq 2 ]]; then
  prepare_image "$2" host-image
  host_sha=$image_sha
  host_dir=$metadata_root/host
  install -d -m 0755 "$host_dir"
  install -m 0644 "$layer_dir/host-image/top-hash" "$host_dir/top-hash"
  install -m 0644 "$layer_dir/host-image/layer-sha256" "$host_dir/layer-sha256"
fi

publish_arguments=(
  --base-image "$artifact_base_image"
  --target-image "$artifact_image"
  --layer-dir "$layer_dir"
  --label "org.opencontainers.image.title=NICo local host and DPU PXE artifacts"
  --label "org.opencontainers.image.description=Static NICo-local PXE artifacts and controller-selected install images"
  --label "io.vm.nico-local.dpu-image-sha256=$dpu_sha"
)
if [[ -n "$host_sha" ]]; then
  publish_arguments+=(--label "io.vm.nico-local.host-image-sha256=$host_sha")
fi
"$publisher" "${publish_arguments[@]}"

rm -rf -- "$work_dir"
work_dir=
trap - EXIT HUP INT TERM
printf '%s\n' "$artifact_image"
