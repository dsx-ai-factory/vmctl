#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
DISCOVERY_WAIT_SECONDS=${NICO_LOCAL_DISCOVERY_WAIT_SECONDS:-90}
DPU_NUMBERS=${NICO_LOCAL_DPU_NUMBERS:-"1 2 3"}

for number in $DPU_NUMBERS; do
  case "$number" in
    1|2|3) ;;
    *)
      echo "NICO_LOCAL_DPU_NUMBERS accepts only space-separated DPU numbers 1, 2, and 3" >&2
      exit 2
      ;;
  esac
done

if [ "$DISCOVERY_WAIT_SECONDS" -gt 0 ]; then
  echo "waiting ${DISCOVERY_WAIT_SECONDS}s for NICo to discover the newly registered BMCs"
  sleep "$DISCOVERY_WAIT_SECONDS"
fi

blank_targets=
for number in $DPU_NUMBERS; do
  machine="nico-local-dpu-$number"
  guest_arch=$(timeout 5 "$VM_BIN" --state-dir "$STATE_DIR" shell "$machine" -- \
    uname -m 2>/dev/null || true)
  if [ "$guest_arch" = "aarch64" ] && \
    timeout 5 "$VM_BIN" --state-dir "$STATE_DIR" shell "$machine" -- \
      test -f /run/vm-behavioral-dpu-ready >/dev/null 2>&1; then
    echo "$machine already has the behavioral DPU OS; leaving it running"
    continue
  fi
  if [ -n "$guest_arch" ] && [ "$guest_arch" != "aarch64" ]; then
    echo "$machine is a stale $guest_arch VM; recreating it as aarch64"
  fi
  blank_targets="$blank_targets $machine"
done

[ -n "$blank_targets" ] || exit 0

# A process restart is not enough to re-arm every AAVMF PXE failure mode: the
# target disk and firmware boot state may already have been consumed. Destroy
# only the still-blank members and their disposable DPU BMCs through a scoped
# stack manifest, then let the complete manifest recreate both sides with fresh
# disks, current immutable configuration, and new durable power bindings.
reset_manifest=$(mktemp "${TMPDIR:-/tmp}/nico-local-dpu-reset.XXXXXX.yaml")
recreate_manifest=$(mktemp "${TMPDIR:-/tmp}/nico-local-dpu-recreate.XXXXXX.yaml")
trap 'rm -f "$reset_manifest" "$recreate_manifest"' EXIT HUP INT TERM
printf '%s\n' 'name: nico-local' 'vms:' >"$reset_manifest"
for machine in $blank_targets; do
  number=${machine#nico-local-dpu-}
  printf '  %s:\n    image: nico-local/dpu-target\n' "$machine" >>"$reset_manifest"
  printf '  nico-local-dpu-bmc-%s:\n    image: nico-local/bmc\n' "$number" >>"$reset_manifest"
done

# Materialize complete definitions for the blank targets and their paired DPU
# BMCs. Destroying a target removes its durable power binding, so reconciling
# the retained BMC is required to authorize post-flash Redfish power control.
# Avoid evaluating the rest of the stack so a one-DPU PXE retry does not depend
# on mutable image tags and configuration belonging to unrelated retained VMs.
awk -v targets="$blank_targets" '
  BEGIN {
    print "name: nico-local"
    print ""
    print "networks:"
    print "  bmc-admin:"
    print "    mtu: 1500"
    print "  fabric:"
    print "    mtu: 1500"
    count = split(targets, machines, " ")
    for (item_index = 1; item_index <= count; item_index++) {
      if (machines[item_index] == "") {
        continue
      }
      wanted[machines[item_index]] = 1
      number = machines[item_index]
      sub(/^nico-local-dpu-/, "", number)
      wanted["nico-local-dpu-bmc-" number] = 1
      print "  host-link-" number ":"
      print "    mtu: 1500"
    }
    print ""
    print "vms:"
  }
  /^  nico-local-[^:]+:$/ {
    machine = $0
    sub(/^  /, "", machine)
    sub(/:$/, "", machine)
    emit = machine in wanted
  }
  emit { print }
' "$example_dir/vm.yaml" >"$recreate_manifest"

"$VM_BIN" --state-dir "$STATE_DIR" stack validate -f "$example_dir/vm.yaml"
"$VM_BIN" --state-dir "$STATE_DIR" stack validate -f "$recreate_manifest"
"$VM_BIN" --state-dir "$STATE_DIR" stack down --force -f "$reset_manifest"
"$VM_BIN" --state-dir "$STATE_DIR" stack up -f "$recreate_manifest"
for machine in $blank_targets; do
  echo "$machine recreated with a fresh disk for its one-shot NICo PXE boot"
done
