#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

firmware_installer=/opt/forge/nico-local-dpf-firmware-installer
if [ -x "$firmware_installer" ]; then
  # Keep the service journal as well as its configured console output.
  exec "$firmware_installer"
fi

if [ -w /dev/console ]; then
  exec >/dev/console 2>&1
fi

environment_file=${VM_NICO_ENVIRONMENT_FILE:-/etc/vm/environment}
environment_wait_seconds=120
image_disk=/dev/vda
convert_attempts=3
metadata_path=public/blobs/internal/dpu-image

for ((attempt = 1; attempt <= environment_wait_seconds; attempt++)); do
  if [ -f "$environment_file" ]; then
    break
  fi
  sleep 1
done
if [ ! -f "$environment_file" ]; then
  echo "cloud-init did not create $environment_file within ${environment_wait_seconds}s" >&2
  exit 1
fi

. "$environment_file"
: "${NICO_LOCAL_PXE_DPU_ORIGIN:?NICO_LOCAL_PXE_DPU_ORIGIN is required}"
case "$NICO_LOCAL_PXE_DPU_ORIGIN" in
  http://*|https://*) ;;
  *) echo "NICO_LOCAL_PXE_DPU_ORIGIN must be an HTTP or HTTPS origin" >&2; exit 1 ;;
esac
metadata_url="${NICO_LOCAL_PXE_DPU_ORIGIN%/}/$metadata_path"

image_hash=$(curl --fail --retry 5 --retry-all-errors -k -L "$metadata_url/top-hash")
image_digest=${image_hash#sha256:}
case "$image_digest" in
  *[!0-9a-f]*|'') echo "the published DPU image hash is invalid: $image_hash" >&2; exit 1 ;;
esac
if [ "${#image_digest}" -ne 64 ]; then
  echo "the published DPU image hash is invalid: $image_hash" >&2
  exit 1
fi

image_sha=$(curl --fail --retry 5 --retry-all-errors -k -L "$metadata_url/layer-sha256")
case "$image_sha" in
  *[!0-9a-f]*|'') echo "the published DPU image checksum is invalid: $image_sha" >&2; exit 1 ;;
esac
if [ "${#image_sha}" -ne 64 ]; then
  echo "the published DPU image checksum is invalid: $image_sha" >&2
  exit 1
fi

image_path=$metadata_path/layers/$image_digest/disk.qcow2
image_url="${NICO_LOCAL_PXE_DPU_ORIGIN%/}/$image_path"

echo "Verifying remote image $image_url"
actual_sha=$(
  curl --fail --retry 5 --retry-all-errors -k -L "$image_url" |
    sha256sum |
    awk '{print $1}'
)
if [ "$actual_sha" != "$image_sha" ]; then
  echo "Image checksum validation failed: expected $image_sha, got $actual_sha" >&2
  exit 1
fi

for attempt in $(seq 1 "$convert_attempts"); do
  echo "Streaming $image_url to $image_disk (attempt $attempt/$convert_attempts)"
  if qemu-img convert -p -f qcow2 -O raw -S 0 \
      "$image_url" "$image_disk"; then
    sync
    echo "Verifying the installed image (attempt $attempt/$convert_attempts)"
    if qemu-img compare -f qcow2 -F raw \
        "$image_url" "$image_disk"; then
      break
    fi
    if [ "$attempt" -eq "$convert_attempts" ]; then
      echo "Installed image verification failed after $convert_attempts attempts" >&2
      exit 1
    fi
    echo "Installed image verification failed; retrying the complete image" >&2
  else
    if [ "$attempt" -eq "$convert_attempts" ]; then
      echo "Image conversion failed after $convert_attempts attempts" >&2
      exit 1
    fi
    echo "Image conversion attempt $attempt failed; retrying the complete image" >&2
  fi
  sleep $((attempt * 5))
done
sync
sgdisk -epv "$image_disk"
partprobe "$image_disk"
sync
blockdev --flushbufs "$image_disk"

echo "Image installed; rebooting"
systemctl reboot
