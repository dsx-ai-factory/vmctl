#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
. "$example_dir/topology.sh"

VM_BIN=${VM_BIN:-$(command -v vm)}
number=${1:-1}
[[ $number =~ ^[1-8]$ && $number -le $NICO_LOCAL_HOST_COUNT ]] || {
  echo "usage: verify-installer-media.sh [1..$NICO_LOCAL_HOST_COUNT]" >&2; exit 2;
}
target=nico-local-dpf-dpu-$number
bmc=nico-local-dpf-dpu-bmc-$number
media_path=/redfish/v1/Systems/Bluefield/VirtualMedia/ConfigCd
credentials=${NICO_LOCAL_BMC_USERNAME:-root}:${NICO_LOCAL_BMC_PASSWORD:-0penBmc}

redfish() {
  timeout --kill-after=5s 30s "$VM_BIN" shell "$bmc" -- curl --fail --silent --show-error --insecure \
    --user "$credentials" --header 'Content-Type: application/json' "$@"
}
boot_id() { timeout --kill-after=5s 30s "$VM_BIN" shell "$target" -- cat /proc/sys/kernel/random/boot_id; }
completion_id() { timeout --kill-after=5s 30s "$VM_BIN" shell "$target" -- sudo cat /boot/efi/NICO/INSTALLED; }

before=$(boot_id)
completed=$(completion_id)
[[ $completed =~ ^[0-9a-f]{32}$ ]] || {
  echo "$target has no valid completed installer operation" >&2; exit 1;
}
media=$(redfish "https://127.0.0.1$media_path")
selection=$(jq -ce '
  select(.Inserted == true and .WriteProtected == true) |
  {Image, MediaId:.Oem.VM.MediaId} |
  select((.Image | type == "string") and (.MediaId | type == "string" and length > 0))
' <<<"$media")
id=$(jq -er .MediaId <<<"$selection")
attempt=$(timeout --kill-after=5s 30s "$VM_BIN" shell "$bmc" -- /usr/local/libexec/vm-bmc-virsh boot-selection power-target)
jq -e --arg id "$id" '.attempt.media_id == $id and .attempt.state == "started" and .reserved == null' \
  <<<"$attempt" >/dev/null

# Acknowledging this completed attempt must not reset or reinstall the target.
ack=$(redfish --request POST --data "$selection" "https://127.0.0.1$media_path/Actions/Oem/VM.BootOnce")
jq -e --argjson expected "$selection" '.Image == $expected.Image and .MediaId == $expected.MediaId' \
  <<<"$ack" >/dev/null
for observation in 1 2 3 4 5; do
  sleep 2
  [[ $(boot_id) == "$before" && $(completion_id) == "$completed" ]] || {
    echo "$target replayed a completed installation request" >&2; exit 1;
  }
done
echo "$target completed an explicit media install; the identical BMC request does not replay its boot"
