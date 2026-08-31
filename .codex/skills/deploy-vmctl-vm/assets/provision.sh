#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly MINIMUM_ROOT_BYTES=214748364800

sudo cloud-init status --wait

grow_output=''
if ! grow_output=$(sudo growpart /dev/vda 1 2>&1); then
  partition_bytes=$(lsblk -bndo SIZE /dev/vda1)
  if ((partition_bytes < MINIMUM_ROOT_BYTES)); then
    printf '%s\n%s\n' 'failed to grow the root partition to 200 GiB' "$grow_output" >&2
    exit 1
  fi
  printf '%s\n' 'warning: root partition already spans the required space' >&2
fi

sudo resize2fs /dev/vda1
root_bytes=$(df -B1 --output=size / | awk 'NR == 2 { print $1 }')
if ((root_bytes < MINIMUM_ROOT_BYTES)); then
  printf 'root filesystem is too small: %s bytes; expected at least %s\n' \
    "$root_bytes" "$MINIMUM_ROOT_BYTES" >&2
  exit 1
fi

sudo cloud-init clean --logs
sudo rm -f /var/lib/dbus/machine-id
sudo truncate -s 0 /etc/machine-id
