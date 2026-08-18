#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

PATH="$(dirname -- "$VM_BIN"):$PATH"
export PATH

# Guest first-boot services configure the gateway and form K3s. Tower waits on
# those readiness contracts and performs all NICo deployment and acceptance.
"$VM_BIN" --state-dir "$STATE_DIR" stack build -f "$repo_root/examples/network-services/vm.yaml"
"$VM_BIN" --state-dir "$STATE_DIR" stack build -f "$example_dir/vm.yaml"
"$VM_BIN" --state-dir "$STATE_DIR" stack up -f "$example_dir/vm.yaml"
"$VM_BIN" --state-dir "$STATE_DIR" health --wait --timeout 75m nico-tower
