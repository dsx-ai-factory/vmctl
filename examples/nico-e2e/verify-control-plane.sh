#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

for node in site-controller-1 site-controller-2 site-controller-3; do
  "$VM_BIN" --state-dir "$STATE_DIR" health -q "$node" |
    grep "^$node[[:space:]]healthy$" >/dev/null
done
echo "three guest-bootstrapped site-controller nodes are healthy"
