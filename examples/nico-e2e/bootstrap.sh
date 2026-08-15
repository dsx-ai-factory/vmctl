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

wait_for_node() {
  node=$1
  attempt=0
  while ! vm_cmd shell site-controller-1 -- sudo k3s kubectl get node "$node" \
    >/dev/null 2>&1; do
    attempt=$((attempt + 1))
    if [ "$attempt" -ge 300 ]; then
      echo "timed out waiting for Kubernetes node $node" >&2
      exit 1
    fi
    sleep 2
  done
}

write_gateway_netplan() {
  cat <<'EOF'
network:
  version: 2
  ethernets:
    enp0s3:
      addresses: [10.120.0.1/24]
    enp0s4:
      addresses: [10.121.0.1/24]
EOF
}

write_node_netplan() {
  site_address=$1
  oob_address=$2
  cat <<EOF
network:
  version: 2
  ethernets:
    enp0s3:
      addresses: [$site_address/24]
      routes:
        - to: default
          via: 10.120.0.1
      nameservers:
        addresses: [10.120.0.1]
    enp0s4:
      addresses: [$oob_address/24]
EOF
}

write_dnsmasq_config() {
  cat <<'EOF'
interface=enp0s3
interface=enp0s4
bind-dynamic
dhcp-authoritative
dhcp-range=10.120.0.100,10.120.0.149,255.255.255.0,12h
dhcp-option=tag:enp0s3,option:router,10.120.0.1
dhcp-option=tag:enp0s3,option:dns-server,10.120.0.1
no-resolv
server=10.0.2.3
EOF
}

write_nftables_config() {
  egress_interface=$1
  cat <<EOF
table inet vm_nico_gateway {
  chain forward {
    type filter hook forward priority filter; policy accept;
  }
  chain postrouting {
    type nat hook postrouting priority srcnat; policy accept;
    oifname "$egress_interface" masquerade
  }
}
EOF
}

write_registry_proxy_service() {
  cat <<'EOF'
[Unit]
Description=Proxy the lab registry to the host-side registry
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/bin/socat TCP-LISTEN:5000,bind=10.120.0.1,reuseaddr,fork TCP:10.0.2.2:5000
Restart=always

[Install]
WantedBy=multi-user.target
EOF
}

write_nico_api_proxy_service() {
  cat <<'EOF'
[Unit]
Description=Proxy the host-published NICo API and debug UI
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/bin/socat TCP-LISTEN:8443,reuseaddr,fork TCP:10.120.0.176:443
Restart=always
RestartSec=2

[Install]
WantedBy=multi-user.target
EOF
}

write_server_config() {
  cat <<EOF
node-name: site-controller-1
node-ip: "10.120.0.11"
advertise-address: "10.120.0.11"
tls-san:
  - "10.120.0.11"
flannel-iface: enp0s3
cluster-cidr: "$POD_CIDR"
service-cidr: "$SERVICE_CIDR"
kube-apiserver-arg:
  - "token-auth-file=/etc/rancher/k3s/nico-tower-tokens.csv"
disable:
  - traefik
  - servicelb
write-kubeconfig-mode: "0600"
EOF
}

write_agent_config() {
  node=$1
  address=$2
  token=$3
  cat <<EOF
server: "https://10.120.0.11:6443"
token: "$token"
node-name: "$node"
node-ip: "$address"
flannel-iface: enp0s3
EOF
}

write_registry_config() {
  cat <<'EOF'
mirrors:
  "10.120.0.1:5000":
    endpoint:
      - "http://10.120.0.1:5000"
EOF
}

# The reused gateway image has one managed NIC. Replace its network services
# with the two-plane NICo topology before configuring the controllers.
default_route=$(vm_cmd shell nico-gateway -- ip -4 route show default)
egress_interface=$(printf '%s\n' "$default_route" | awk 'NR == 1 {print $5}')
if [ -z "$egress_interface" ]; then
  echo "could not discover the gateway egress interface" >&2
  exit 1
fi

write_gateway_netplan |
  vm_cmd shell nico-gateway -- sudo tee /tmp/90-vm.yaml >/dev/null
write_dnsmasq_config |
  vm_cmd shell nico-gateway -- sudo tee /tmp/vm-nico-dhcp.conf >/dev/null
write_nftables_config "$egress_interface" |
  vm_cmd shell nico-gateway -- sudo tee /tmp/vm-nico-gateway.nft >/dev/null
write_registry_proxy_service |
  vm_cmd shell nico-gateway -- sudo tee /tmp/vm-nico-registry-proxy.service >/dev/null
write_nico_api_proxy_service |
  vm_cmd shell nico-gateway -- sudo tee /tmp/vm-nico-api-proxy.service >/dev/null
vm_cmd shell nico-gateway -- sudo install -m 0600 /tmp/90-vm.yaml /etc/netplan/90-vm.yaml
vm_cmd shell nico-gateway -- sudo rm -f /etc/dnsmasq.d/vm-kubernetes.conf
vm_cmd shell nico-gateway -- sudo install -m 0644 \
  /tmp/vm-nico-dhcp.conf /etc/dnsmasq.d/vm-nico.conf
vm_cmd shell nico-gateway -- sudo install -m 0644 \
  /tmp/vm-nico-gateway.nft /etc/nftables.conf
vm_cmd shell nico-gateway -- sudo install -m 0644 \
  /tmp/vm-nico-registry-proxy.service \
  /etc/systemd/system/vm-nico-registry-proxy.service
vm_cmd shell nico-gateway -- sudo install -m 0644 \
  /tmp/vm-nico-api-proxy.service \
  /etc/systemd/system/vm-nico-api-proxy.service
vm_cmd shell nico-gateway -- sudo netplan apply
vm_cmd shell nico-gateway -- sudo systemctl daemon-reload
vm_cmd shell nico-gateway -- sudo systemctl restart nftables dnsmasq
vm_cmd shell nico-gateway -- sudo systemctl enable --now vm-nico-registry-proxy.service
vm_cmd shell nico-gateway -- sudo systemctl enable --now vm-nico-api-proxy.service
vm_cmd shell nico-gateway -- sudo rm -f \
  /tmp/90-vm.yaml /tmp/vm-nico-dhcp.conf /tmp/vm-nico-gateway.nft \
  /tmp/vm-nico-registry-proxy.service /tmp/vm-nico-api-proxy.service

index=1
for node in site-controller-1 site-controller-2 site-controller-3; do
  site_address="10.120.0.1$index"
  oob_address="10.121.0.1$index"
  write_node_netplan "$site_address" "$oob_address" |
    vm_cmd shell "$node" -- sudo tee /tmp/90-vm.yaml >/dev/null
  vm_cmd shell "$node" -- sudo install -m 0600 /tmp/90-vm.yaml /etc/netplan/90-vm.yaml
  vm_cmd shell "$node" -- sudo rm -f /etc/netplan/50-cloud-init.yaml
  vm_cmd shell "$node" -- sudo rm -f /tmp/90-vm.yaml
  vm_cmd shell "$node" -- sudo netplan apply
  vm_cmd shell "$node" -- sudo install -d -m 0755 /etc/rancher/k3s
  write_registry_config |
    vm_cmd shell "$node" -- sudo tee /tmp/registries.yaml >/dev/null
  vm_cmd shell "$node" -- sudo install -m 0600 \
    /tmp/registries.yaml /etc/rancher/k3s/registries.yaml
  vm_cmd shell "$node" -- sudo rm -f /tmp/registries.yaml
  index=$((index + 1))
done

# The tower receives the same disposable lab credential through its own
# config drive. K3s static-token authentication keeps deployment traffic on
# the private site-controller plane without copying an admin kubeconfig from
# the host or invoking deployment commands through vm shell.
vm_cmd shell site-controller-1 -- sudo sh -s <<'CONFIGURE_TOWER_TOKEN'
set -eu
. /etc/vm/environment
: "${NICO_TOWER_TOKEN:?NICO_TOWER_TOKEN is required}"
install -d -m 0755 /etc/rancher/k3s
umask 077
printf '%s,tower,nico-tower,"system:masters"\n' "$NICO_TOWER_TOKEN" \
  > /etc/rancher/k3s/nico-tower-tokens.csv
CONFIGURE_TOWER_TOKEN

write_server_config |
  vm_cmd shell site-controller-1 -- sudo tee /tmp/k3s-config.yaml >/dev/null
vm_cmd shell site-controller-1 -- sudo install -d -m 0755 /etc/rancher/k3s
vm_cmd shell site-controller-1 -- sudo install -m 0600 \
  /tmp/k3s-config.yaml /etc/rancher/k3s/config.yaml
vm_cmd shell site-controller-1 -- sudo rm -f /tmp/k3s-config.yaml
vm_cmd shell site-controller-1 -- sudo env \
  INSTALL_K3S_SKIP_DOWNLOAD=true INSTALL_K3S_EXEC=server \
  /usr/local/libexec/k3s-install.sh
wait_for_node site-controller-1
vm_cmd shell site-controller-1 -- sudo k3s kubectl wait \
  --for=condition=Ready node/site-controller-1 --timeout=10m

token=$(vm_cmd shell site-controller-1 -- sudo cat /var/lib/rancher/k3s/server/node-token)
if [ -z "$token" ]; then
  echo "K3s did not create an agent join token" >&2
  exit 1
fi

for entry in site-controller-2:10.120.0.12 site-controller-3:10.120.0.13; do
  node=${entry%%:*}
  address=${entry#*:}
  write_agent_config "$node" "$address" "$token" |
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

wait_for_node site-controller-2
wait_for_node site-controller-3
vm_cmd shell site-controller-1 -- sudo k3s kubectl wait \
  --for=condition=Ready nodes --all --timeout=10m
