#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

vm_cmd() {
  "$VM_BIN" --state-dir "$STATE_DIR" "$@"
}

VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" "$example_dir/verify-vpc-state.sh"
vm_cmd shell nico-tower -- sudo /opt/nico/bin/nico-vpc delete

for dpu in nico-dpu-1 nico-dpu-2; do
  if vm_cmd shell "$dpu" -- sudo ovs-vsctl br-exists br-vpc; then
    echo "$dpu retained br-vpc after NICo VPC deletion" >&2
    exit 1
  fi
done
if vm_cmd shell nico-workload-1 -- ping -c 1 -W 2 10.123.0.3; then
  echo "workloads remained connected after NICo VPC deletion" >&2
  exit 1
fi

vm_cmd shell nico-tower -- sudo /opt/nico/bin/nico-vpc apply
VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" "$example_dir/verify-vpc-state.sh"
echo "NICo VPC create/delete/recreate lifecycle is healthy"
