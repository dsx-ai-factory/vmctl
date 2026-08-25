#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

stack_ps=$("$VM_BIN" --state-dir "$STATE_DIR" stack -f "$example_dir/vm.yaml" ps)
running_count=$(printf '%s\n' "$stack_ps" | awk 'NR > 1 && $1 ~ /^rms-local-/ && $2 == "running" { count++ } END { print count + 0 }')
[[ "$running_count" == 3 ]] || {
  echo "RMS local stack has $running_count running VMs, expected 3" >&2
  printf '%s\n' "$stack_ps" >&2
  exit 1
}

verify_guest() {
  local machine=$1
  local expected_type=$2
  local expected_rack_type=$3
  local expected_shelf_type=$4
  local expected_busbar_type=$5

  "$VM_BIN" --state-dir "$STATE_DIR" shell "$machine" -- sudo bash -lc '
    set -euo pipefail
    source /etc/vm/environment
    test -f /run/rms-local/ready
    /usr/local/libexec/rms-local-verify-inventory
    test "$(stratumsimctl -o name builder validate /etc/rms-local/device.yaml)" = valid
    systemctl is-active --quiet stratumsim.service
    curl -kfsS --max-time 5 --user root:0penBmc \
      "https://${RMS_LOCAL_BMC_ADDRESS%/*}:443/redfish/v1/" >/dev/null
    curl -kfsS --max-time 5 --user nvosadmin:nvos-password \
      "https://${RMS_LOCAL_NVOS_ADDRESS%/*}:443/nvue_v1/system/image" >/dev/null
    timeout 3 bash -c "</dev/tcp/${RMS_LOCAL_NVOS_ADDRESS%/*}/22"
    timeout 3 bash -c "</dev/tcp/${RMS_LOCAL_NVOS_ADDRESS%/*}/9370"
    timeout 3 bash -c "</dev/tcp/${RMS_LOCAL_NVOS_ADDRESS%/*}/9339"
    jq -e --arg expected "$1" --arg expected_rack "$2" \
      --arg expected_shelf "$3" --arg expected_busbar "$4" \
      ".equipment | length == 4 and
       any(.[]; .type == \$expected) and
       any(.[]; .type == \$expected_rack) and
       any(.[]; .type == \$expected_shelf) and
       any(.[]; .type == \$expected_busbar)" \
      /etc/rms-local/device.yaml >/dev/null
  ' -- "$expected_type" "$expected_rack_type" "$expected_shelf_type" "$expected_busbar_type"
  printf '%s (%s) OK\n' "$machine" "$expected_type"
}

verify_guest rms-local-gb200-switch gb200-nvl-switch-tray gb200-nvl72-rack gb200-power-shelf-33kw gb200-rack-busbar-1400a
verify_guest rms-local-gb300-switch gb300-nvl-switch-tray gb300-nvl72-rack gb300-power-shelf-33kw gb300-rack-busbar-1400a
verify_guest rms-local-vr-switch vera-rubin-nvl-switch-tray vera-rubin-nvl72-rack vera-rubin-power-shelf-110kw vera-rubin-rack-busbar-5000a

echo "Three profile-configured Stratum switch VMs and all management protocols are healthy"
