#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

vm_cmd() {
  "$VM_BIN" --state-dir "$STATE_DIR" "$@"
}

for node in kube-control-1 kube-worker-1 kube-worker-2; do
  vm_cmd shell "$node" -- true
done

nodes=$(vm_cmd shell kube-control-1 -- sudo k3s kubectl get nodes --no-headers)
printf '%s\n' "$nodes"

count=$(printf '%s\n' "$nodes" | awk '$2 == "Ready" {count++} END {print count + 0}')
if [ "$count" -ne 3 ]; then
  echo "expected exactly three Ready Kubernetes nodes, found $count" >&2
  exit 1
fi
for node in kube-control-1 kube-worker-1 kube-worker-2; do
  printf '%s\n' "$nodes" | awk -v node="$node" '$1 == node && $2 == "Ready" {found=1} END {exit !found}'
done

vm_cmd shell kube-control-1 -- sudo k3s kubectl get nodes -o wide
