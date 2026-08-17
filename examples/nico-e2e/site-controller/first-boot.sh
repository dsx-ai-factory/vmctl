#!/bin/bash
set -euo pipefail

. /etc/vm/environment
: "${K3S_NODE_NAME:?K3S_NODE_NAME is required}"
: "${K3S_NODE_ADDRESS:?K3S_NODE_ADDRESS is required}"
: "${K3S_OOB_ADDRESS:?K3S_OOB_ADDRESS is required}"
: "${K3S_CLUSTER_TOKEN:?K3S_CLUSTER_TOKEN is required}"
: "${K3S_ROLE:?K3S_ROLE is required}"

case "$K3S_CLUSTER_TOKEN" in
  (*[!0-9a-f]*|'')
    echo "K3S_CLUSTER_TOKEN must be a lowercase hexadecimal string" >&2
    exit 1
    ;;
esac
if [ "${#K3S_CLUSTER_TOKEN}" -ne 64 ]; then
  echo "K3S_CLUSTER_TOKEN must contain exactly 64 hexadecimal characters" >&2
  exit 1
fi
printf '%s\n' "$(printf '%s' "$K3S_CLUSTER_TOKEN" | sha256sum | cut -c1-12)" \
  >/run/vm-nico-k3s-token-fingerprint

install -d -m 0755 /etc/rancher/k3s
cat >/etc/netplan/90-vm.yaml <<EOF
network:
  version: 2
  ethernets:
    enp0s3:
      addresses: [$K3S_NODE_ADDRESS/24]
      routes:
        - to: default
          via: 10.120.0.1
      nameservers:
        addresses: [10.120.0.1]
    enp0s4:
      addresses: [$K3S_OOB_ADDRESS/24]
      routes:
        - to: 10.124.0.0/24
          via: 10.121.0.1
EOF
rm -f /etc/netplan/50-cloud-init.yaml
netplan apply
cat >/etc/rancher/k3s/registries.yaml <<'EOF'
mirrors:
  "10.120.0.1:5000":
    endpoint:
      - "http://10.120.0.1:5000"
EOF

case "$K3S_ROLE" in
  server)
    : "${NICO_TOWER_TOKEN:?NICO_TOWER_TOKEN is required on the server}"
    case "$NICO_TOWER_TOKEN" in
      (*[!0-9a-f]*|'')
        echo "NICO_TOWER_TOKEN must be a lowercase hexadecimal string" >&2
        exit 1
        ;;
    esac
    if [ "${#NICO_TOWER_TOKEN}" -ne 64 ]; then
      echo "NICO_TOWER_TOKEN must contain exactly 64 hexadecimal characters" >&2
      exit 1
    fi
    umask 077
    printf '%s,tower,nico-tower,"system:masters"\n' "$NICO_TOWER_TOKEN" \
      >/etc/rancher/k3s/nico-tower-tokens.csv
    cat >/etc/rancher/k3s/config.yaml <<EOF
token: "$K3S_CLUSTER_TOKEN"
node-name: "$K3S_NODE_NAME"
node-ip: "$K3S_NODE_ADDRESS"
advertise-address: "$K3S_NODE_ADDRESS"
tls-san: ["$K3S_NODE_ADDRESS"]
flannel-iface: enp0s3
cluster-cidr: "10.42.0.0/16"
service-cidr: "10.43.0.0/16"
kube-apiserver-arg:
  - "token-auth-file=/etc/rancher/k3s/nico-tower-tokens.csv"
disable: [traefik, servicelb]
write-kubeconfig-mode: "0600"
EOF
    env INSTALL_K3S_SKIP_DOWNLOAD=true INSTALL_K3S_EXEC=server \
      /usr/local/libexec/k3s-install.sh
    for attempt in $(seq 1 300); do
      /usr/local/bin/k3s kubectl get node "$K3S_NODE_NAME" >/dev/null 2>&1 && break
      [ "$attempt" -ne 300 ] || exit 1
      sleep 2
    done
    ;;
  agent)
    cat >/etc/rancher/k3s/config.yaml <<EOF
server: "https://10.120.0.11:6443"
token: "$K3S_CLUSTER_TOKEN"
node-name: "$K3S_NODE_NAME"
node-ip: "$K3S_NODE_ADDRESS"
flannel-iface: enp0s3
EOF
    for attempt in $(seq 1 300); do
      curl -kfsS --connect-timeout 2 https://10.120.0.11:6443/ping >/dev/null 2>&1 && break
      [ "$attempt" -ne 300 ] || exit 1
      sleep 2
    done
    env INSTALL_K3S_SKIP_DOWNLOAD=true INSTALL_K3S_EXEC=agent \
      /usr/local/libexec/k3s-install.sh
    systemctl is-active --quiet k3s-agent
    ;;
  *) echo "unsupported K3S_ROLE: $K3S_ROLE" >&2; exit 1 ;;
esac

touch /run/vm-nico-site-controller-ready
