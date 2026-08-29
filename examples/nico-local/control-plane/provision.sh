#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

source_dir=/opt/nico

cloud-init status --wait
/snap/bin/microk8s status --wait-ready
/snap/bin/microk8s kubectl rollout status \
  deployment/nico-api -n nico-system --timeout=15m
/snap/bin/microk8s kubectl rollout status \
  deployment/nico-rest-api -n nico-rest --timeout=15m
test -d "$source_dir/pxe"
test -s /usr/share/nico/forge-scout

install -d -m 0755 \
  /usr/share/nico-local/boot-artifacts \
  /usr/share/nico-local/k8s \
  /usr/share/nico-local/source \
  /usr/local/libexec
install -m 0755 /tmp/nico-local-build-pxe-artifacts \
  /usr/local/libexec/nico-local-build-pxe-artifacts
install -m 0644 /tmp/nico-local-pxe-Dockerfile \
  /usr/share/nico-local/boot-artifacts/Dockerfile
install -m 0644 /tmp/nico-local-pxe-dhcp.network \
  /usr/share/nico-local/boot-artifacts/dhcp.network
install -m 0755 /tmp/nico-local-pxe-disk-imaging \
  /usr/share/nico-local/boot-artifacts/disk-imaging.sh
go build -trimpath -o /usr/share/nico-local/boot-artifacts/nico-local-tftpd \
  /tmp/nico-local-tftpd.go
cp -a "$source_dir/pxe" /usr/share/nico-local/source/pxe
install -m 0755 /tmp/nico-local-attach \
  /usr/share/nico-local/attach-nico.sh
install -m 0755 /tmp/nico-local-detach \
  /usr/share/nico-local/detach-nico.sh
install -m 0755 /tmp/nico-local-seed-credentials \
  /usr/share/nico-local/seed-credentials.sh
install -m 0755 /tmp/nico-local-provision \
  /usr/share/nico-local/provision.sh
install -m 0755 /tmp/nico-local-provision-lab \
  /usr/share/nico-local/provision-lab.sh
install -m 0644 /tmp/nico-local-networks.yaml \
  /usr/share/nico-local/k8s/networks.yaml
install -m 0644 /tmp/nico-local-dhcp-relay.yaml \
  /usr/share/nico-local/k8s/dhcp-relay.yaml
install -m 0644 /tmp/nico-local-pxe-patch.json \
  /usr/share/nico-local/k8s/pxe-patch.json

# Booting this child during construction consumes the parent image's staged
# certificate refresh. Restage it so the first real lab boot refreshes against
# the cloud-init-configured admin and fabric topology.
/usr/local/libexec/vm-nico-prepare-certificate-refresh

cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
