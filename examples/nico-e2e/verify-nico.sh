#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

vm_cmd() {
  "$VM_BIN" --state-dir "$STATE_DIR" "$@"
}

kubectl() {
  vm_cmd shell site-controller-1 -- sudo k3s kubectl "$@"
}

kubectl wait --for=condition=Available deployment/nico-api \
  -n nico-system --timeout=15m
kubectl wait --for=condition=Available deployment/nico-bmc-proxy \
  -n nico-system --timeout=15m

postgres_status=$(kubectl get postgresql nico-pg-cluster -n postgres \
  -o jsonpath='{.status.PostgresClusterStatus}')
if [ "$postgres_status" != "Running" ]; then
  echo "expected NICo Postgres cluster Running, found $postgres_status" >&2
  exit 1
fi

vault_ready=$(kubectl get statefulset vault -n vault \
  -o jsonpath='{.status.readyReplicas}')
if [ "${vault_ready:-0}" -ne 3 ]; then
  echo "expected three Ready Vault replicas, found ${vault_ready:-0}" >&2
  exit 1
fi

api_vip=$(kubectl get service nico-api-external -n nico-system \
  -o jsonpath='{.status.loadBalancer.ingress[0].ip}')
if [ "$api_vip" != "10.120.0.176" ]; then
  echo "expected NICo API VIP 10.120.0.176, found ${api_vip:-<none>}" >&2
  exit 1
fi
vm_cmd shell site-controller-2 -- curl -kfsS --connect-timeout 5 \
  "https://$api_vip/" >/dev/null

unbound_pvcs=$(kubectl get pvc -A --no-headers |
  awk '$3 != "Bound" {print}')
if [ -n "$unbound_pvcs" ]; then
  echo "NICo deployment has unbound PVCs:" >&2
  printf '%s\n' "$unbound_pvcs" >&2
  exit 1
fi

kubectl get deployments,statefulsets,pods,services,pvc -A -o wide
