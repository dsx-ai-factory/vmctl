#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

export DEBIAN_FRONTEND=noninteractive

cloud-init status --wait
apt-get update
apt-get install -y --no-install-recommends \
  ca-certificates conntrack curl docker-buildx docker.io git golang-go \
  iptables jq make openssh-client patch python3 qemu-user-binfmt snapd

install -d -m 0755 /etc/modules-load.d /etc/sysctl.d /etc/vm /usr/local/bin /usr/local/libexec
install -m 0644 /tmp/nico-microk8s-defaults /etc/vm/nico-microk8s-defaults
install -m 0755 /tmp/vm-first-boot /usr/local/libexec/vm-first-boot
install -m 0755 /tmp/vm-nico-enable-addons /usr/local/libexec/vm-nico-enable-addons
install -m 0755 /tmp/vm-nico-wait-registry /usr/local/libexec/vm-nico-wait-registry
install -m 0755 /tmp/vm-nico-configure-containerd-storage /usr/local/libexec/vm-nico-configure-containerd-storage
install -m 0755 /tmp/vm-nico-cleanup-containerd-image /usr/local/libexec/vm-nico-cleanup-containerd-image
install -m 0755 /tmp/kubectl /usr/local/bin/kubectl
install -m 0755 /tmp/helm /usr/local/bin/helm
: >/etc/vm/environment
chmod 0600 /etc/vm/environment

cat >/etc/modules-load.d/nico-microk8s.conf <<'MODULES'
br_netfilter
overlay
MODULES

cat >/etc/sysctl.d/99-nico-microk8s.conf <<'SYSCTL'
net.bridge.bridge-nf-call-iptables = 1
net.bridge.bridge-nf-call-ip6tables = 1
net.ipv4.ip_forward = 1
SYSCTL

/usr/local/libexec/vm-first-boot
systemctl enable --now docker.service

helmfile_version=1.7.2
case "$(dpkg --print-architecture)" in
  amd64)
    helmfile_arch=amd64
    helmfile_sha256=7f09def5bfc6ebd33cbfded74c19f4e58757b0f44887902663d5dc67ac640ff5
    ;;
  arm64)
    helmfile_arch=arm64
    helmfile_sha256=7a6b9e5d0fe45849029b165e005d9f46da09cec825fde141af52254aaa1e2585
    ;;
  *)
    echo "unsupported NICo dependency architecture: $(dpkg --print-architecture)" >&2
    exit 1
    ;;
esac
helmfile_archive=/tmp/helmfile_${helmfile_version}_linux_${helmfile_arch}.tar.gz
curl --fail --location --silent --show-error \
  --output "$helmfile_archive" \
  "https://github.com/helmfile/helmfile/releases/download/v${helmfile_version}/helmfile_${helmfile_version}_linux_${helmfile_arch}.tar.gz"
printf '%s  %s\n' "$helmfile_sha256" "$helmfile_archive" | sha256sum --check --strict
tar -xzf "$helmfile_archive" -C /usr/local/bin helmfile
rm -f "$helmfile_archive"
helmfile --version

sh /tmp/vm-nico-clean-apt-cache
rm -rf /var/lib/apt/lists/*
cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
