#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

environment_file=${VM_NICO_SCOUT_ENVIRONMENT_FILE:-/etc/vm/environment}
state_directory=${VM_NICO_SCOUT_STATE_DIRECTORY:-/var/lib/vm-nico-scout}
scout_binary=${VM_NICO_SCOUT_BINARY:-/opt/forge/forge-scout}
root_ca=${VM_NICO_SCOUT_ROOT_CA:-/opt/forge/forge_root.pem}
sync_binary=${VM_NICO_SCOUT_SYNC_BINARY:-/usr/bin/sync}

. "$environment_file"

: "${NICO_CORE_API:?NICO_CORE_API is required}"
: "${NICO_PXE_URL:?NICO_PXE_URL is required}"
: "${DPU_MACHINE_INTERFACE_ID:?DPU_MACHINE_INTERFACE_ID is required}"
: "${DPU_FACTORY_MAC:?DPU_FACTORY_MAC is required}"
export DPU_FACTORY_MAC

completion_marker=$state_directory/completed
if [ -f "$completion_marker" ]; then
  if [ -s "$root_ca" ]; then
    echo "NICo DPU Scout discovery already completed for this installed image"
    exit 0
  fi
  echo "NICo DPU Scout completion marker has no usable root CA; repeating discovery" >&2
  rm -f -- "$completion_marker"
fi

install -d -m 0755 "$state_directory"
root_ca_url=${NICO_PXE_URL%/}/public/blobs/internal/site-root.pem
root_ca_download=$(mktemp "$state_directory/site-root.XXXXXX")
cleanup_root_ca_download() {
  rm -f -- "$root_ca_download"
}
trap cleanup_root_ca_download EXIT HUP INT TERM
curl --fail --silent --show-error \
  --retry 12 --retry-all-errors --retry-delay 2 \
  --connect-timeout 2 --max-time 10 \
  --output "$root_ca_download" "$root_ca_url"
test -s "$root_ca_download"
install -m 0644 "$root_ca_download" "$root_ca"
"$sync_binary" -f "$root_ca"
rm -f -- "$root_ca_download"
trap - EXIT HUP INT TERM

test -x "$scout_binary"
test -s "$root_ca"

attempt=1
while [ "$attempt" -le 120 ]; do
  if curl --silent --show-error --output /dev/null \
    --connect-timeout 2 --max-time 5 --cacert "$root_ca" "$NICO_CORE_API"; then
    break
  fi
  if [ "$attempt" -eq 120 ]; then
    echo "NICo API did not become reachable for DPU Scout discovery" >&2
    exit 1
  fi
  attempt=$((attempt + 1))
  sleep 5
done

RUST_LOG=${RUST_LOG:-info} "$scout_binary" \
  --api="$NICO_CORE_API" \
  --root-ca="$root_ca" \
  --machine-interface-id="$DPU_MACHINE_INTERFACE_ID" \
  --mode=standalone \
  auto-detect

install -m 0644 /dev/null "$completion_marker"
"$sync_binary" -f "$completion_marker"
echo "NICo DPU Scout discovery completed ($DPU_MACHINE_INTERFACE_ID)"
