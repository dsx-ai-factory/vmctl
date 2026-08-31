#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

if [ -w /dev/console ]; then
  exec >/dev/console 2>&1
fi

image_url=NICO_LOCAL_IMAGE_URL
image_sha=NICO_LOCAL_IMAGE_SHA256
image_disk=/dev/vda
convert_attempts=3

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

root_partition=${image_disk}1
echo "Repairing the installed root filesystem on $root_partition"
fsck_status=0
e2fsck -f -y "$root_partition" || fsck_status=$?
if [ "$fsck_status" -ge 4 ]; then
  echo "Installed root filesystem repair failed with status $fsck_status" >&2
  exit 1
fi
echo "Verifying the repaired root filesystem on $root_partition"
fsck_status=0
e2fsck -f -n "$root_partition" || fsck_status=$?
if [ "$fsck_status" -ne 0 ]; then
  echo "Installed root filesystem verification failed with status $fsck_status" >&2
  exit 1
fi
sync
blockdev --flushbufs "$image_disk"

echo "Image installed; rebooting"
systemctl reboot
