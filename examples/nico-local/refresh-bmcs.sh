#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
. "$example_dir/select-instances.sh"
nico_local_select_instances

command -v jq >/dev/null 2>&1 || {
  echo "refreshing NICo BMCs requires jq" >&2
  exit 1
}

# Both host and DPU BMCs share nico-local/bmc. Scope teardown to those six
# machines. The scoped up manifest must also declare their power targets, so
# preserve each target's durable machine definition instead of reconciling it
# against a possibly newer copy of the example stack.
down_manifest=$(mktemp "${TMPDIR:-/tmp}/nico-local-bmc-down.XXXXXX.yaml")
up_manifest=$(mktemp "${TMPDIR:-/tmp}/nico-local-bmc-up.XXXXXX.json")
target_inspections=$(mktemp "${TMPDIR:-/tmp}/nico-local-bmc-targets.XXXXXX.json")
trap 'rm -f "$down_manifest" "$up_manifest" "$target_inspections"' EXIT HUP INT TERM
printf '%s\n' 'name: nico-local' 'vms:' >"$down_manifest"
for number in $NICO_LOCAL_DPU_NUMBERS; do
  printf '  nico-local-host-bmc-%s:\n    image: nico-local/bmc\n' "$number" >>"$down_manifest"
  printf '  nico-local-dpu-bmc-%s:\n    image: nico-local/bmc\n' "$number" >>"$down_manifest"
  "$VM_BIN" --state-dir "$STATE_DIR" inspect "nico-local-host-$number" >>"$target_inspections"
  "$VM_BIN" --state-dir "$STATE_DIR" inspect "nico-local-dpu-$number" >>"$target_inspections"
done

selected_json=$(printf '%s\n' $NICO_LOCAL_DPU_NUMBERS | jq -s 'map(tonumber)')

jq -s --argjson selected "$selected_json" '
  def target_config:
    {
      image: .image,
      arch: .arch,
      nic_model: .nic_model,
      firmware: .firmware,
      cpus: .cpus,
      memory_mib: .memory_mib,
      max_nic_slots: .max_nic_slots,
      nics: [.nics[] |
        {network: .network_name, mac: .mac} +
        (if (.ip // "") == "" then {} else {ip: .ip} end)
      ],
      allow_egress: (.allow_egress // false),
      env: ((.env // {}) | with_entries(.value = {value: .value}))
    } +
    (if ((.smbios_manufacturer // "") != "" or
         (.smbios_product // "") != "" or
         (.smbios_serial // "") != "")
     then {smbios: ({
       manufacturer: (.smbios_manufacturer // ""),
       product: (.smbios_product // ""),
       serial: (.smbios_serial // "")
     } | with_entries(select(.value != "")))}
     else {}
     end);

  (reduce .[] as $machine ({};
    .[$machine.name] = ($machine | target_config))) as $targets |
  reduce $selected[] as $number (
    {version: "0.1", name: "nico-local", vms: $targets};
    (($number | tostring) | if length == 1 then "0" + . else . end) as $octet |
    .vms["nico-local-host-bmc-\($number)"] = {
      image: "nico-local/bmc",
      smbios: {
        manufacturer: "NICo Local",
        product: "Host BMC",
        serial: ($number | tostring)
      },
      power_target: "nico-local-host-\($number)",
      nics: [{network: "bmc-admin", mac: "02:00:00:\($octet):00:04"}],
      allow_egress: true,
      env: {
        BMC_HARDWARE_PROFILE: {value: "hpe_proliant_dl380a_gen11"},
        BMC_DPU_COUNT: {value: "1"}
      }
    } |
    .vms["nico-local-dpu-bmc-\($number)"] = {
      image: "nico-local/bmc",
      smbios: {
        manufacturer: "NICo Local",
        product: "DPU BMC",
        serial: ($number | tostring)
      },
      power_target: "nico-local-dpu-\($number)",
      nics: [{network: "bmc-admin", mac: "02:00:00:\($octet):00:01"}],
      allow_egress: true,
      env: {
        BMC_HARDWARE_PROFILE: {value: "hpe_proliant_dl380a_gen11"},
        BMC_DPU_COUNT: {value: "1"}
      }
    }
  )
' "$target_inspections" >"$up_manifest"

"$VM_BIN" --state-dir "$STATE_DIR" stack validate -f "$example_dir/vm.yaml"
"$VM_BIN" --state-dir "$STATE_DIR" stack validate -f "$up_manifest"
"$VM_BIN" --state-dir "$STATE_DIR" stack down --force -f "$down_manifest"
"$VM_BIN" --state-dir "$STATE_DIR" stack up -f "$up_manifest"
VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" "$example_dir/start-power-controller.sh"

echo "refreshed BMCs for selected systems $NICO_LOCAL_DPU_NUMBERS; host and DPU-agent VMs remained running"
