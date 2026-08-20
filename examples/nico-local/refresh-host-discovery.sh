#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

: "${NICO_LOCAL_BMC_IMAGE:?export NICO_LOCAL_BMC_IMAGE before refreshing host discovery}"
: "${NICO_LOCAL_DPU_AGENT_IMAGE:?export NICO_LOCAL_DPU_AGENT_IMAGE before refreshing host discovery}"

# The host discovery feature changes both the node image and the shared BMC
# image. Materialize complete definitions for exactly those consumers so
# mutable image tags on the retained DPU guests are not evaluated.
refresh_manifest=$(mktemp "${TMPDIR:-/tmp}/nico-local-host-discovery-refresh.XXXXXX.yaml")
down_manifest=$(mktemp "${TMPDIR:-/tmp}/nico-local-host-discovery-down.XXXXXX.yaml")
trap 'rm -f "$refresh_manifest" "$down_manifest"' EXIT HUP INT TERM
printf '%s\n' 'name: nico-local' 'vms:' >"$down_manifest"
for number in 1 2 3; do
  printf '  nico-local-host-%s:\n    image: nico-local/node\n' "$number" >>"$down_manifest"
  printf '  nico-local-host-bmc-%s:\n    image: nico-local/bmc\n' "$number" >>"$down_manifest"
  printf '  nico-local-dpu-bmc-%s:\n    image: nico-local/bmc\n' "$number" >>"$down_manifest"
done
awk '
  BEGIN {
    print "name: nico-local"
    print ""
    print "networks:"
    print "  bmc-admin:"
    print "    mtu: 1500"
    for (number = 1; number <= 3; number++) {
      print "  host-link-" number ":"
      print "    mtu: 1500"
    }
    print ""
    print "vms:"
  }
  /^  nico-local-(host-[123]|host-bmc-[123]|dpu-bmc-[123]):$/ { emit = 1 }
  /^  nico-local-/ && !/^  nico-local-(host-[123]|host-bmc-[123]|dpu-bmc-[123]):$/ { emit = 0 }
  emit { print }
' "$example_dir/vm.yaml" >"$refresh_manifest"

"$VM_BIN" --state-dir "$STATE_DIR" stack validate -f "$example_dir/vm.yaml"
"$VM_BIN" --state-dir "$STATE_DIR" stack validate -f "$refresh_manifest"
"$VM_BIN" --state-dir "$STATE_DIR" stack down --force -f "$down_manifest"
"$VM_BIN" --state-dir "$STATE_DIR" stack up -f "$refresh_manifest"
VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" "$example_dir/start-power-controller.sh"

echo "refreshed three hosts and six BMCs; DPU-agent VMs remained running"
