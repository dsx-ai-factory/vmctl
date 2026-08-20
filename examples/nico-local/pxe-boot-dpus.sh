#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
DISCOVERY_WAIT_SECONDS=${NICO_LOCAL_DISCOVERY_WAIT_SECONDS:-90}

if [ "$DISCOVERY_WAIT_SECONDS" -gt 0 ]; then
  echo "waiting ${DISCOVERY_WAIT_SECONDS}s for NICo to discover the newly registered BMCs"
  sleep "$DISCOVERY_WAIT_SECONDS"
fi

blank_targets=
for number in 1 2 3; do
  machine="nico-local-dpu-$number"
  if timeout 5 "$VM_BIN" --state-dir "$STATE_DIR" shell "$machine" -- \
    test -f /run/vm-behavioral-dpu-ready >/dev/null 2>&1; then
    echo "$machine already has the behavioral DPU OS; leaving it running"
    continue
  fi
  blank_targets="$blank_targets $machine"
done

[ -n "$blank_targets" ] || exit 0
: "${NICO_LOCAL_BMC_IMAGE:?export NICO_LOCAL_BMC_IMAGE before recreating blank DPUs}"
: "${NICO_LOCAL_DPU_AGENT_IMAGE:?export NICO_LOCAL_DPU_AGENT_IMAGE before recreating blank DPUs}"

# A process restart is not enough to re-arm every OVMF/iPXE failure mode: the
# target disk and firmware boot state may already have been consumed. Destroy
# only the still-blank members through a scoped stack manifest, then let the
# complete manifest recreate those missing members with fresh blank disks.
reset_manifest=$(mktemp "${TMPDIR:-/tmp}/nico-local-dpu-reset.XXXXXX.yaml")
trap 'rm -f "$reset_manifest"' EXIT HUP INT TERM
printf '%s\n' 'name: nico-local' 'vms:' >"$reset_manifest"
for machine in $blank_targets; do
  printf '  %s:\n    image: nico-local/dpu-target\n' "$machine" >>"$reset_manifest"
done

"$VM_BIN" --state-dir "$STATE_DIR" stack validate -f "$example_dir/vm.yaml"
"$VM_BIN" --state-dir "$STATE_DIR" stack down --force -f "$reset_manifest"
"$VM_BIN" --state-dir "$STATE_DIR" stack up -f "$example_dir/vm.yaml"
for machine in $blank_targets; do
  echo "$machine recreated with a fresh disk for its one-shot NICo PXE boot"
done
