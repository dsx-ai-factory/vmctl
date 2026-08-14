#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

vm_cmd() {
  "$VM_BIN" --state-dir "$STATE_DIR" "$@"
}

for node in dual-node-1 dual-node-2; do
  vm_cmd shell "$node" -- ip -brief address show admin0
  vm_cmd shell "$node" -- ip -brief address show dataplane0
done

vm_cmd shell dual-node-1 -- ping -c 2 -I admin0 10.80.0.12
vm_cmd shell dual-node-1 -- ping -c 2 -I dataplane0 10.81.0.12
vm_cmd shell dual-node-2 -- ping -c 2 -I admin0 10.80.0.11
vm_cmd shell dual-node-2 -- ping -c 2 -I dataplane0 10.81.0.11

test "$(vm_cmd shell dual-node-1 -- cat /sys/class/net/admin0/mtu)" = 1500
test "$(vm_cmd shell dual-node-1 -- cat /sys/class/net/dataplane0/mtu)" = 1400
