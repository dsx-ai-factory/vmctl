#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

vm_cmd() {
  "$VM_BIN" --state-dir "$STATE_DIR" "$@"
}

state=$(vm_cmd shell nico-tower -- sudo /opt/nico/bin/nico-vpc status)
vpc_id=$(printf '%s\n' "$state" | jq -er 'select(.vpc_id) | .vpc_id' | head -n1)
prefix_id=$(printf '%s\n' "$state" | jq -er 'select(.prefix_id) | .prefix_id' | head -n1)
vni=$(printf '%s\n' "$state" | jq -er 'select(.vni) | .vni' | head -n1)

for dpu in nico-dpu-1 nico-dpu-2; do
  vm_cmd shell "$dpu" -- sudo ovs-vsctl br-exists br-vpc
  vm_cmd shell "$dpu" -- sudo ovs-vsctl list-ports br-vpc | grep -Fx host0 >/dev/null
  vm_cmd shell "$dpu" -- sudo ovs-vsctl list-ports br-vpc | grep -Fx vxlan0 >/dev/null
  vm_cmd shell "$dpu" -- sudo ovs-vsctl get interface vxlan0 type | grep -Fx vxlan >/dev/null
  vm_cmd shell "$dpu" -- sudo ovs-vsctl get interface vxlan0 options | grep -F "key=\"$vni\"" >/dev/null
  vm_cmd shell "$dpu" -- sudo ovs-vsctl get interface vxlan0 external_ids | grep -F "$vpc_id" >/dev/null
  vm_cmd shell "$dpu" -- sudo ovs-vsctl get interface vxlan0 external_ids | grep -F "$prefix_id" >/dev/null
  vm_cmd shell "$dpu" -- sudo ovs-ofctl dump-flows br-vpc | grep -F 'actions=NORMAL' >/dev/null
done

vm_cmd shell nico-workload-1 -- ping -c 2 -W 2 10.123.0.3
vm_cmd shell nico-workload-2 -- ping -c 2 -W 2 10.123.0.2
echo "NICo VPC identity matches both behavioral DPU dataplanes"
