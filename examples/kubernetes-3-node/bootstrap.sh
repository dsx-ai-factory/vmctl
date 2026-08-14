#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)

# shellcheck disable=SC1091
. "$example_dir/versions.env"

VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

vm_cmd() {
  "$VM_BIN" --state-dir "$STATE_DIR" "$@"
}

node_ip() {
  vm_cmd shell "$1" -- ip -4 -o addr show dev enp0s3 scope global |
    awk '{split($4, address, "/"); print address[1]; exit}'
}

wait_for_node() {
  node=$1
  attempt=0
  while ! vm_cmd shell kube-control-1 -- sudo k3s kubectl get node "$node" \
    >/dev/null 2>&1; do
    attempt=$((attempt + 1))
    if [ "$attempt" -ge 300 ]; then
      echo "timed out waiting for Kubernetes node $node" >&2
      exit 1
    fi
    sleep 2
  done
}

write_server_config() {
  address=$1
  cat <<EOF
node-name: kube-control-1
node-ip: "$address"
advertise-address: "$address"
tls-san:
  - "$address"
flannel-iface: enp0s3
cluster-cidr: "$POD_CIDR"
service-cidr: "$SERVICE_CIDR"
disable:
  - traefik
  - servicelb
write-kubeconfig-mode: "0600"
EOF
}

write_agent_config() {
  node=$1
  address=$2
  control_address=$3
  token=$4
  cat <<EOF
server: "https://$control_address:6443"
token: "$token"
node-name: "$node"
node-ip: "$address"
flannel-iface: enp0s3
EOF
}

control_ip=$(node_ip kube-control-1)
if [ -z "$control_ip" ]; then
  echo "could not discover kube-control-1 address on enp0s3" >&2
  exit 1
fi

write_server_config "$control_ip" |
  vm_cmd shell kube-control-1 -- sudo tee /tmp/k3s-config.yaml >/dev/null
vm_cmd shell kube-control-1 -- sudo install -d -m 0755 /etc/rancher/k3s
vm_cmd shell kube-control-1 -- sudo install -m 0600 \
  /tmp/k3s-config.yaml /etc/rancher/k3s/config.yaml
vm_cmd shell kube-control-1 -- sudo rm -f /tmp/k3s-config.yaml
vm_cmd shell kube-control-1 -- sudo env \
  INSTALL_K3S_SKIP_DOWNLOAD=true INSTALL_K3S_EXEC=server \
  /usr/local/libexec/k3s-install.sh
wait_for_node kube-control-1
vm_cmd shell kube-control-1 -- sudo k3s kubectl wait \
  --for=condition=Ready node/kube-control-1 --timeout=10m

token=$(vm_cmd shell kube-control-1 -- sudo cat /var/lib/rancher/k3s/server/node-token)
if [ -z "$token" ]; then
  echo "K3s did not create a worker join token" >&2
  exit 1
fi

for node in kube-worker-1 kube-worker-2; do
  address=$(node_ip "$node")
  if [ -z "$address" ]; then
    echo "could not discover $node address on enp0s3" >&2
    exit 1
  fi
  write_agent_config "$node" "$address" "$control_ip" "$token" |
    vm_cmd shell "$node" -- sudo tee /tmp/k3s-config.yaml >/dev/null
  vm_cmd shell "$node" -- sudo install -d -m 0755 /etc/rancher/k3s
  vm_cmd shell "$node" -- sudo install -m 0600 \
    /tmp/k3s-config.yaml /etc/rancher/k3s/config.yaml
  vm_cmd shell "$node" -- sudo rm -f /tmp/k3s-config.yaml
  vm_cmd shell "$node" -- sudo env \
    INSTALL_K3S_SKIP_DOWNLOAD=true INSTALL_K3S_SKIP_START=true \
    INSTALL_K3S_EXEC=agent \
    /usr/local/libexec/k3s-install.sh
  vm_cmd shell "$node" -- sudo systemctl start --no-block k3s-agent
done

wait_for_node kube-worker-1
wait_for_node kube-worker-2
vm_cmd shell kube-control-1 -- sudo k3s kubectl wait \
  --for=condition=Ready nodes --all --timeout=10m
