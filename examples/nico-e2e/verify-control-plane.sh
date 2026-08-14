#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

vm_cmd() {
  "$VM_BIN" --state-dir "$STATE_DIR" "$@"
}

for node in site-controller-1 site-controller-2 site-controller-3; do
  vm_cmd shell "$node" -- true
  vm_cmd shell "$node" -- ping -c 1 -W 2 10.120.0.1 >/dev/null
  vm_cmd shell "$node" -- ping -c 1 -W 2 10.121.0.1 >/dev/null
  vm_cmd shell "$node" -- getent hosts github.com >/dev/null
done

nodes=$(vm_cmd shell site-controller-1 -- sudo k3s kubectl get nodes --no-headers)
printf '%s\n' "$nodes"

count=$(printf '%s\n' "$nodes" | awk '$2 == "Ready" {count++} END {print count + 0}')
if [ "$count" -ne 3 ]; then
  echo "expected exactly three Ready site-controller nodes, found $count" >&2
  exit 1
fi

for node in site-controller-1 site-controller-2 site-controller-3; do
  printf '%s\n' "$nodes" |
    awk -v node="$node" '$1 == node && $2 == "Ready" {found=1} END {exit !found}'
done

vm_cmd shell site-controller-1 -- sudo k3s kubectl get nodes -o wide
vm_cmd shell site-controller-1 -- sudo k3s kubectl get pods -A
