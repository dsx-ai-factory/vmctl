#!/bin/sh
set -eu

if [ "$#" -ne 0 ]; then
  echo "usage: $0" >&2
  exit 2
fi

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

"$VM_BIN" --state-dir "$STATE_DIR" health --wait --timeout 45m nico-tower
VM_BIN="$VM_BIN" VM_STATE_DIR="$STATE_DIR" "$example_dir/verify-nico.sh"
