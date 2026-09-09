#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

export DEBIAN_FRONTEND=noninteractive
kubernetes_minor=${NICO_LOCAL_KUBERNETES_MINOR:-v1.32}

case "$kubernetes_minor" in
  v[0-9]*.[0-9]*) ;;
  *) echo "invalid Kubernetes minor version: $kubernetes_minor" >&2; exit 2 ;;
esac
apt-get update
apt-get -o Dpkg::Options::=--force-confold install -y --no-install-recommends \
  ca-certificates \
  conntrack \
  containerd \
  curl \
  ethtool \
  gpg \
  iptables \
  lldpd \
  socat

install -d -m 0755 /etc/apt/keyrings
curl --fail --silent --show-error --location \
  "https://pkgs.k8s.io/core:/stable:/$kubernetes_minor/deb/Release.key" |
  gpg --dearmor --yes -o /etc/apt/keyrings/kubernetes-apt-keyring.gpg
printf '%s\n' \
  "deb [signed-by=/etc/apt/keyrings/kubernetes-apt-keyring.gpg] https://pkgs.k8s.io/core:/stable:/$kubernetes_minor/deb/ /" \
  >/etc/apt/sources.list.d/kubernetes.list

apt-get update
apt-get -o Dpkg::Options::=--force-confold install -y --no-install-recommends \
  kubeadm kubelet kubectl
apt-mark hold kubeadm kubelet kubectl

install -d -m 0755 /etc/containerd
containerd config default >/etc/containerd/config.toml
sed -i \
  -e 's/SystemdCgroup = false/SystemdCgroup = true/' \
  -e 's|config_path = ""|config_path = "/etc/containerd/certs.d"|' \
  /etc/containerd/config.toml
install -d -m 0755 /etc/containerd/certs.d

cat >/etc/modules-load.d/kubernetes.conf <<'EOF'
overlay
br_netfilter
EOF
cat >/etc/sysctl.d/99-kubernetes.conf <<'EOF'
net.bridge.bridge-nf-call-iptables = 1
net.bridge.bridge-nf-call-ip6tables = 1
net.ipv4.ip_forward = 1
EOF

systemctl enable --now containerd.service
systemctl disable --now kubelet.service
apt-get clean
rm -rf /var/lib/apt/lists/*
