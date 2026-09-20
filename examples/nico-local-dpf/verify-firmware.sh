#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$example_dir/topology.sh"
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$(command -v vm || true)}
BMC_USERNAME=${NICO_LOCAL_BMC_USERNAME:-root}
BMC_PASSWORD=${NICO_LOCAL_BMC_PASSWORD:-nico-local-rotated}
BMC_WAIT_SECONDS=${NICO_LOCAL_BMC_WAIT_SECONDS:-300}
BMC_RETRY_DELAY_SECONDS=${NICO_LOCAL_BMC_RETRY_DELAY_SECONDS:-5}

command -v jq >/dev/null 2>&1 || {
  echo "jq is required to verify NICo BMC firmware" >&2
  exit 1
}

check_inventory() {
  bmc=$1
  inventory_id=$2
  expected=$3
  url="https://127.0.0.1/redfish/v1/UpdateService/FirmwareInventory/$inventory_id"
  deadline=$(( $(date +%s) + BMC_WAIT_SECONDS ))
  while :; do
    if document=$(
      "$VM_BIN" shell "$bmc" -- \
        curl --fail --silent --show-error --insecure \
          --user "$BMC_USERNAME:$BMC_PASSWORD" "$url" 2>/dev/null
    ); then
      break
    fi
    if [ "$(date +%s)" -ge "$deadline" ]; then
      echo "$bmc did not expose $inventory_id within ${BMC_WAIT_SECONDS}s" >&2
      exit 1
    fi
    sleep "$BMC_RETRY_DELAY_SECONDS"
  done
  actual=$(printf '%s\n' "$document" | jq -er '.Version')
  [ "$actual" = "$expected" ] || {
    echo "$bmc reported $inventory_id version $actual; expected $expected" >&2
    exit 1
  }
}

for number in $host_numbers; do
  for role in host dpu; do
    bmc="nico-local-dpf-$role-bmc-$number"
    check_inventory "$bmc" BMC_Firmware BF-25.10-20
    check_inventory "$bmc" DPU_UEFI 4.13.2-12-g943a91640d
    check_inventory "$bmc" DPU_BSP 4.13.2
    check_inventory "$bmc" Bluefield_FW_ERoT 00.02.0195.0000_n02
    check_inventory "$bmc" DPU_NIC 32.47.2682
  done
done

echo "all host and DPU BMC views report the pinned BlueField firmware tuple"
