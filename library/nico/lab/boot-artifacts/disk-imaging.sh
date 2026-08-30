#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

image_url=NICO_LOCAL_IMAGE_URL
image_sha=NICO_LOCAL_IMAGE_SHA256
image_disk=/dev/vda
convert_attempts=3
payload_fsck_root=${NICO_LOCAL_PAYLOAD_FSCK_ROOT:-/opt/forge/payload-fsck}
payload_fsck=$payload_fsck_root/e2fsck
payload_fsck_loader=$payload_fsck_root/ld-linux-aarch64.so.1
payload_fsck_libraries=$payload_fsck_root/lib
payload_fsck_config=$payload_fsck_root/e2fsck.conf

run_payload_fsck() {
  set +e
  E2FSCK_CONFIG="$payload_fsck_config" \
    "$payload_fsck_loader" \
    --library-path "$payload_fsck_libraries" \
    "$payload_fsck" "$@"
  fsck_status=$?
  set -e
  case "$fsck_status" in
    0|1) ;;
    *)
      echo "Payload filesystem check failed with status $fsck_status" >&2
      return "$fsck_status"
      ;;
  esac
}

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
    echo "Comparing the installed disk with $image_url"
    if qemu-img compare -p -f qcow2 -F raw \
        "$image_url" "$image_disk"; then
      break
    fi
    echo "Installed disk comparison failed on attempt $attempt" >&2
  else
    echo "Image conversion attempt $attempt failed" >&2
  fi
  if [ "$attempt" -eq "$convert_attempts" ]; then
    echo "Image conversion or verification failed after $convert_attempts attempts" >&2
    exit 1
  fi
  echo "Retrying the complete image" >&2
  sleep $((attempt * 5))
done
sync
echo "Repairing installed filesystem with payload-compatible tools"
run_payload_fsck -f -y "${image_disk}1"
run_payload_fsck -f -n "${image_disk}1"
sgdisk -epv "$image_disk"
partprobe "$image_disk"
udevadm settle
sync

echo "Image installed; rebooting"
systemctl reboot
