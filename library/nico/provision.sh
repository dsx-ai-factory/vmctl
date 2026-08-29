#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

export DEBIAN_FRONTEND=noninteractive

cloud-init status --wait
apt-get update
apt-get install -y --no-install-recommends conntrack iptables snapd

install -d -m 0755 /etc/modules-load.d /etc/sysctl.d /etc/vm /usr/local/bin /usr/local/libexec
install -m 0644 /tmp/nico-microk8s-defaults /etc/vm/nico-microk8s-defaults
install -m 0755 /tmp/vm-first-boot /usr/local/libexec/vm-first-boot
install -m 0755 /tmp/kubectl /usr/local/bin/kubectl
install -m 0755 /tmp/helm /usr/local/bin/helm
install -m 0755 /tmp/vm-nico-prepare-certificate-refresh \
  /usr/local/libexec/vm-nico-prepare-certificate-refresh
install -m 0755 /tmp/vm-nico-refresh-certificates \
  /usr/local/libexec/vm-nico-refresh-certificates

cat >/etc/modules-load.d/nico-microk8s.conf <<'MODULES'
br_netfilter
overlay
MODULES

cat >/etc/sysctl.d/99-nico-microk8s.conf <<'SYSCTL'
net.bridge.bridge-nf-call-iptables = 1
net.bridge.bridge-nf-call-ip6tables = 1
net.ipv4.ip_forward = 1
SYSCTL

# MicroK8s is intentionally installed by the final VM's first-boot hook. An
# installation during image construction would publish one shared cluster CA,
# administrator key, and dqlite identity in every clone of this artifact.
cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
