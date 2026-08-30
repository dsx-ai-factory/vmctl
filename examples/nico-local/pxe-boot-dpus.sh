#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
LIFECYCLE_WAIT_SECONDS=${NICO_LOCAL_LIFECYCLE_WAIT_SECONDS:-${NICO_LOCAL_DISCOVERY_WAIT_SECONDS:-1200}}
. "$example_dir/select-instances.sh"
nico_local_select_instances
DPU_NUMBERS=$NICO_LOCAL_DPU_NUMBERS

case "$LIFECYCLE_WAIT_SECONDS" in
  ''|*[!0-9]*)
    echo "NICO_LOCAL_LIFECYCLE_WAIT_SECONDS must be a non-negative integer" >&2
    exit 2
    ;;
esac

wait_dir=$(mktemp -d "${TMPDIR:-/tmp}/nico-local-dpu-lifecycle.XXXXXX")
case "$wait_dir" in
  "${TMPDIR:-/tmp}"/nico-local-dpu-lifecycle.*) ;;
  *) echo "refusing unsafe DPU lifecycle workspace: $wait_dir" >&2; exit 1 ;;
esac
cleanup() {
  [ -z "${reset_manifest:-}" ] || rm -f "$reset_manifest"
  [ -z "${recreate_manifest:-}" ] || rm -f "$recreate_manifest"
  case "$wait_dir" in
    "${TMPDIR:-/tmp}"/nico-local-dpu-lifecycle.*) rm -rf -- "$wait_dir" ;;
  esac
}
trap cleanup EXIT HUP INT TERM

target_ready() {
  machine=$1
  guest_arch=$(timeout 5 "$VM_BIN" --state-dir "$STATE_DIR" shell "$machine" -- \
    uname -m 2>/dev/null || true)
  [ "$guest_arch" = aarch64 ] &&
    timeout 5 "$VM_BIN" --state-dir "$STATE_DIR" shell "$machine" -- \
      test -f /run/vm-behavioral-dpu-ready >/dev/null 2>&1
}

runtime_boot_id() {
  "$VM_BIN" --state-dir "$STATE_DIR" inspect "$1" 2>/dev/null |
    jq -er '.runtime.boot_id // empty' 2>/dev/null
}

waiting_targets=
recreate_targets=
for number in $DPU_NUMBERS; do
  machine="nico-local-dpu-$number"
  if target_ready "$machine"; then
    echo "$machine already has the behavioral DPU OS; leaving it running"
    continue
  fi
  guest_arch=$(timeout 5 "$VM_BIN" --state-dir "$STATE_DIR" shell "$machine" -- \
    uname -m 2>/dev/null || true)
  if [ -n "$guest_arch" ] && [ "$guest_arch" != "aarch64" ]; then
    echo "$machine is a stale $guest_arch VM; recreating it as aarch64"
    recreate_targets="$recreate_targets $machine"
    continue
  fi
  initial_boot_id=$(runtime_boot_id "$machine" || true)
  [ -n "$initial_boot_id" ] || {
    echo "could not read the initial runtime boot ID for $machine" >&2
    exit 1
  }
  printf '%s\n' "$initial_boot_id" >"$wait_dir/$number.initial-boot-id"
  waiting_targets="$waiting_targets $machine"
done

if [ -n "$waiting_targets" ] && [ "$LIFECYCLE_WAIT_SECONDS" -eq 0 ]; then
  echo "skipping the NICo lifecycle wait; recreating the selected blank DPU targets immediately"
  recreate_targets="$recreate_targets$waiting_targets"
  waiting_targets=
fi

[ -n "$waiting_targets" ] || {
  blank_targets=$recreate_targets
}

if [ -n "$waiting_targets" ]; then
  echo "waiting up to ${LIFECYCLE_WAIT_SECONDS}s for NICo's onboarding reset or completed DPU installation"
  deadline=$(( $(date +%s) + LIFECYCLE_WAIT_SECONDS ))
  while :; do
    pending_targets=
    for machine in $waiting_targets; do
      number=${machine#nico-local-dpu-}
      [ ! -e "$wait_dir/$number.complete" ] || continue
      if target_ready "$machine"; then
        echo "$machine completed its DPU installation before an external lifecycle reset"
        : >"$wait_dir/$number.complete"
        continue
      fi
      initial_boot_id=$(cat "$wait_dir/$number.initial-boot-id")
      current_boot_id=$(runtime_boot_id "$machine" || true)
      if [ -n "$current_boot_id" ] && [ "$current_boot_id" != "$initial_boot_id" ]; then
        echo "$machine observed NICo's onboarding reset; scheduling a fresh PXE disk"
        printf '%s\n' "$machine" >"$wait_dir/$number.recreate"
        : >"$wait_dir/$number.complete"
        continue
      fi
      pending_targets="$pending_targets $machine"
    done
    [ -n "$pending_targets" ] || break
    if [ "$(date +%s)" -ge "$deadline" ]; then
      echo "NICo did not reset or finish the pending DPU targets within ${LIFECYCLE_WAIT_SECONDS}s:$pending_targets" >&2
      exit 1
    fi
    sleep 5
  done
  for number in $DPU_NUMBERS; do
    [ ! -f "$wait_dir/$number.recreate" ] ||
      recreate_targets="$recreate_targets $(cat "$wait_dir/$number.recreate")"
  done
fi

blank_targets=$recreate_targets
[ -n "$blank_targets" ] || exit 0

# A process restart is not enough to re-arm every AAVMF PXE failure mode: the
# target disk and firmware boot state may already have been consumed. Destroy
# only the still-blank members and their disposable DPU BMCs through a scoped
# stack manifest, then let the complete manifest recreate both sides with fresh
# disks, current immutable configuration, and new durable power bindings.
reset_manifest=$(mktemp "${TMPDIR:-/tmp}/nico-local-dpu-reset.XXXXXX.yaml")
recreate_manifest=$(mktemp "${TMPDIR:-/tmp}/nico-local-dpu-recreate.XXXXXX.yaml")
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
