#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
number=${1:-1}
role=${2:-host}
BMC_USERNAME=${NICO_LOCAL_BMC_USERNAME:-root}
BMC_PASSWORD=${NICO_LOCAL_BMC_PASSWORD:-nico-local-rotated}

case "$number" in 1|2|3) ;; *) echo "usage: $0 [1|2|3] [host|dpu]" >&2; exit 2 ;; esac
case "$role" in
  host) system_id=Self ;;
  dpu) system_id=Bluefield ;;
  *) echo "usage: $0 [1|2|3] [host|dpu]" >&2; exit 2 ;;
esac
target="nico-local-$role-$number"
bmc="nico-local-$role-bmc-$number"

before=$($VM_BIN --state-dir "$STATE_DIR" shell "$target" -- cat /proc/sys/kernel/random/boot_id)
$VM_BIN --state-dir "$STATE_DIR" shell "$bmc" -- \
  curl --fail --silent --show-error --insecure \
    --user "$BMC_USERNAME:$BMC_PASSWORD" \
    --header 'Content-Type: application/json' \
    --request POST \
    --data '{"ResetType":"ForceRestart"}' \
    "https://127.0.0.1/redfish/v1/Systems/$system_id/Actions/ComputerSystem.Reset" >/dev/null

for attempt in $(seq 1 120); do
  if after=$($VM_BIN --state-dir "$STATE_DIR" shell "$target" -- cat /proc/sys/kernel/random/boot_id 2>/dev/null) &&
    [ "$after" != "$before" ]; then
    for report_attempt in $(seq 1 60); do
      marker=/run/nico-host-discovery-boot-reported
      [ "$role" = dpu ] && marker=/run/nico-hardware-shim-ready
      if $VM_BIN --state-dir "$STATE_DIR" shell "$target" -- test -f "$marker" 2>/dev/null; then
        if [ "$role" = host ]; then
          echo "$target rebooted through its NICo-facing Redfish BMC and reported RebootCompleted"
        else
          echo "$target rebooted through its NICo-facing Redfish BMC and restored the DPU hardware shim"
        fi
        exit 0
      fi
      sleep 2
    done
    echo "$target rebooted but its NICo hardware boundary did not recover" >&2
    exit 1
  fi
  sleep 2
done
echo "$target did not obtain a new boot ID after the Redfish ForceRestart" >&2
exit 1
