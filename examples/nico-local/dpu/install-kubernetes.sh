#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

configure_bootstrap_cni() {
  # Noble's Podman package supplies a usable CNI bridge. It lets kubelet start
  # pods before DPF installs Multus, bypassing their service interfaces.
  rm -f -- "$1/87-podman-bridge.conflist"
}

configure_containerd() {
  # NICo may power-cycle a DPU shortly after a pull. Commit unpacked image data
  # before reporting success; containerd 2.1+ requires local pull for sync-fs.
  for containerd_setting in image_pull_with_sync_fs use_local_image_pull; do
    if ! grep -Eq "^[[:space:]]*$containerd_setting = (true|false)$" "$1"; then
      printf 'containerd configuration is missing supported setting: %s\n' \
        "$containerd_setting" >&2
      return 1
    fi
  done
  sed -i \
    -e 's/^\([[:space:]]*image_pull_with_sync_fs = \)false$/\1true/' \
    -e 's/^\([[:space:]]*use_local_image_pull = \)false$/\1true/' \
    -e 's/SystemdCgroup = false/SystemdCgroup = true/' \
    -e 's|config_path = ""|config_path = "/etc/containerd/certs.d"|' \
    "$1"
}

configure_rdma_namespace() {
  install -d -m 0755 "$1" || return
  cat >"$1/20-rdma-netns.conf" <<'EOF'
[Service]
ExecStartPre=/usr/bin/rdma system set netns exclusive
EOF
}

export DEBIAN_FRONTEND=noninteractive
kubernetes_minor=${NICO_LOCAL_KUBERNETES_MINOR:-v1.32}

case "$kubernetes_minor" in
  v[0-9]*.[0-9]*) ;;
  *) echo "invalid Kubernetes minor version: $kubernetes_minor" >&2; exit 2 ;;
esac
apt-get update
# Cloud-init readiness does not imply unattended upgrades have released dpkg.
apt-get -o DPkg::Lock::Timeout=900 -o Dpkg::Options::=--force-confold install -y --no-install-recommends \
  ca-certificates \
  conntrack \
  containerd \
  curl \
  ethtool \
  gpg \
  iptables \
  lldpd \
  iproute2 \
  socat

# The DPU base supplies the HWE kernel and its fwctl module.
# Validate it before publishing an image for native DPF services.
modprobe fwctl
test -d /sys/class/fwctl

install -d -m 0755 /etc/apt/keyrings
curl --fail --silent --show-error --location \
  "https://pkgs.k8s.io/core:/stable:/$kubernetes_minor/deb/Release.key" |
  gpg --dearmor --yes -o /etc/apt/keyrings/kubernetes-apt-keyring.gpg
printf '%s\n' \
  "deb [signed-by=/etc/apt/keyrings/kubernetes-apt-keyring.gpg] https://pkgs.k8s.io/core:/stable:/$kubernetes_minor/deb/ /" \
  >/etc/apt/sources.list.d/kubernetes.list

apt-get update
apt-get -o DPkg::Lock::Timeout=900 -o Dpkg::Options::=--force-confold install -y --no-install-recommends \
  kubeadm kubelet kubectl
apt-mark hold kubeadm kubelet kubectl

install -d -m 0755 /etc/containerd
containerd config default >/etc/containerd/config.toml
configure_containerd /etc/containerd/config.toml
install -d -m 0755 /etc/containerd/certs.d
configure_bootstrap_cni /etc/cni/net.d

cat >/etc/modules-load.d/kubernetes.conf <<'EOF'
overlay
br_netfilter
EOF
cat >/etc/sysctl.d/99-kubernetes.conf <<'EOF'
net.bridge.bridge-nf-call-iptables = 1
net.bridge.bridge-nf-call-ip6tables = 1
net.ipv4.ip_forward = 1
EOF

# Retain the upstream RDMA CNI across provisioning and reboot.
configure_rdma_namespace /etc/systemd/system/kubelet.service.d

systemctl enable --now containerd.service
# DPF starts kubelet after creating SFs on every boot; preserve that ordering.
systemctl disable --now kubelet.service
apt-get clean
rm -rf /var/lib/apt/lists/*
