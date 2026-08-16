#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

vm_cmd() {
  "$VM_BIN" --state-dir "$STATE_DIR" "$@"
}

vm_cmd shell dpu-host -- ip -brief address show host0
vm_cmd shell fabric-peer -- ip -brief address show fabric0
vm_cmd shell behavioral-dpu -- sudo ovs-vsctl br-exists br-fabric
vm_cmd shell behavioral-dpu -- sudo ovs-vsctl list-ports br-fabric | grep -Fx host0
vm_cmd shell behavioral-dpu -- sudo ovs-vsctl list-ports br-fabric | grep -Fx fabric0
vm_cmd shell dpu-host -- ping -c 2 -W 2 10.90.0.3

vm_cmd shell behavioral-dpu -- sudo ovs-vsctl --if-exists del-port br-fabric fabric0
if vm_cmd shell dpu-host -- ping -c 1 -W 2 10.90.0.3; then
  echo "host unexpectedly reached the fabric after removing the DPU fabric port" >&2
  exit 1
fi

vm_cmd shell behavioral-dpu -- sudo /usr/local/libexec/vm-first-boot
vm_cmd shell dpu-host -- ping -c 2 -W 2 10.90.0.3
