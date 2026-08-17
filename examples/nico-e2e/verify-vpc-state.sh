#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

# The tower health gate is published only after it has created two targeted
# NICo instances, observed real-agent NVUE acknowledgements, proved workload
# traffic, deleted everything and proved isolation, then recreated it.
"$VM_BIN" --state-dir "$STATE_DIR" health -q nico-tower |
  grep '^nico-tower[[:space:]]healthy$' >/dev/null
echo "tower-owned NICo real-agent create/delete/recreate acceptance is healthy"
