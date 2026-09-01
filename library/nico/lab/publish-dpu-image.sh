#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -eq 1 && ( "$1" == - || -f "$1" ) ]] || {
  echo "usage: nico-local-publish-dpu-image {-|DPU_IMAGE.vmi}" >&2
  exit 2
}

artifact_base_image=${NICO_LOCAL_PXE_STATIC_ARTIFACT_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local-pxe-static}
artifact_image=${NICO_LOCAL_PXE_ARTIFACT_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts}
publisher=${NICO_LOCAL_OCI_APPEND:-/usr/local/libexec/nico-local-oci-append}

[[ -x "$publisher" ]] || {
  echo "NICo-local OCI publisher is unavailable: $publisher" >&2
  exit 1
}

work_dir=$(mktemp -d /var/tmp/nico-local-dpu.XXXXXX)
cleanup() {
  status=$?
  trap - EXIT
  case "$work_dir" in
    /var/tmp/nico-local-dpu.*) rm -rf -- "$work_dir" ;;
    *) echo "refusing unsafe DPU workspace cleanup: $work_dir" >&2 ;;
  esac
  exit "$status"
}
trap cleanup EXIT HUP INT TERM

dpu_dir=$work_dir/layer/dpu-image
install -d -m 0755 "$dpu_dir"
if [[ "$1" == - ]]; then
  tar -xzf - -C "$dpu_dir"
else
  tar -xzf "$1" -C "$dpu_dir"
fi

dpu_hash=$(jq -er '.topHash' "$dpu_dir/manifest.json")
dpu_digest=${dpu_hash#sha256:}
case "$dpu_digest" in
  *[!0-9a-f]*|'')
    echo "exported DPU image has an invalid top hash: $dpu_hash" >&2
    exit 1
    ;;
esac
[[ ${#dpu_digest} -eq 64 ]] || {
  echo "exported DPU image has an invalid top hash: $dpu_hash" >&2
  exit 1
}
dpu_layer=$dpu_dir/layers/$dpu_digest/disk.qcow2
[[ -s "$dpu_layer" ]] || {
  echo "exported DPU image is missing its top layer: $dpu_layer" >&2
  exit 1
}

dpu_sha=$(sha256sum "$dpu_layer" | awk '{print $1}')
printf '%s\n' "$dpu_hash" >"$dpu_dir/top-hash"
printf '%s\n' "$dpu_sha" >"$dpu_dir/layer-sha256"

"$publisher" \
  --base-image "$artifact_base_image" \
  --target-image "$artifact_image" \
  --layer-dir "$work_dir/layer" \
  --label "org.opencontainers.image.title=NICo local host and DPU PXE artifacts" \
  --label "org.opencontainers.image.description=The static NICo-local PXE bundle plus the streamed site DPU OS" \
  --label "io.vm.nico-local.dpu-image-sha256=$dpu_sha" \
  --label "io.vm.nico-local.dpu-image-hash=$dpu_hash"

rm -rf -- "$work_dir"
work_dir=
trap - EXIT HUP INT TERM
printf '%s\n' "$artifact_image"
