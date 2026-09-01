#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

admin_mac=${1:?admin MAC address is required}
efibootmgr_binary=${VM_NICO_EFIBOOTMGR_BINARY:-efibootmgr}
state_directory=${VM_NICO_HOST_PXE_STATE_DIRECTORY:-/var/lib/vm-nico-local-host}
sync_binary=${VM_NICO_SYNC_BINARY:-/usr/bin/sync}
completion_marker=$state_directory/pxe-boot-staged

[ -f "$completion_marker" ] && exit 0

normalized_mac=$(printf '%s' "$admin_mac" | tr -d : | tr '[:lower:]' '[:upper:]')
if ! printf '%s\n' "$normalized_mac" | grep -Eq '^[0-9A-F]{12}$'; then
  echo "invalid NICo host admin MAC address: $admin_mac" >&2
  exit 1
fi

http_boot_options=$(
  "$efibootmgr_binary" -v |
    sed -n "s/^Boot\([0-9A-Fa-f]\{4\}\).*UEFI HTTPv4 (MAC:${normalized_mac}).*/\1/p" |
    sort -u
)
case "$http_boot_options" in
  '')
    echo "UEFI HTTPv4 boot entry was not found for NICo host admin MAC $admin_mac" >&2
    exit 1
    ;;
  *'
'*)
    echo "multiple UEFI HTTPv4 boot entries were found for NICo host admin MAC $admin_mac" >&2
    exit 1
    ;;
esac

"$efibootmgr_binary" --bootnext "$http_boot_options"
install -d -m 0755 "$state_directory"
install -m 0644 /dev/null "$completion_marker"
"$sync_binary"
echo "staged one-shot NICo host HTTP boot entry $http_boot_options for $admin_mac"
