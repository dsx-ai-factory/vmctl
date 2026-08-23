#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

image_url=NICO_LOCAL_IMAGE_URL
image_sha=NICO_LOCAL_IMAGE_SHA256
image_disk=/dev/vda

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

echo "Streaming $image_url to $image_disk"
qemu-img convert -p -f qcow2 -O raw -S 0 "$image_url" "$image_disk"
sync
sgdisk -epv "$image_disk"
partprobe "$image_disk"

echo "Image installed; rebooting"
systemctl reboot
