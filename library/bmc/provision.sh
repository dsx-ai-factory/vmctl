#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

export DEBIAN_FRONTEND=noninteractive

cloud-init status --wait
apt-get update
apt-get install -y --no-install-recommends curl podman

install -d -m 0755 /etc/containers/registries.conf.d /usr/local/libexec
install -m 0755 /tmp/vm-bmc-virsh /usr/local/libexec/vm-bmc-virsh
install -m 0755 /tmp/vm-run-bmc-mock /usr/local/libexec/vm-run-bmc-mock
install -m 0644 /tmp/vm-bmc-mock.service /etc/systemd/system/vm-bmc-mock.service

# The application is a build input, never a first-boot registry dependency.
(cd /tmp && sha256sum --check bmc-mock.tar.sha256)
podman load --input /tmp/bmc-mock.tar
. /tmp/bmc-image.env
case "$(uname -m)" in aarch64) expected_arch=arm64 ;; x86_64) expected_arch=amd64 ;; *) exit 1 ;; esac
[[ $(podman image inspect "$BMC_MOCK_IMAGE" --format '{{.Architecture}}') == "$expected_arch" ]]
podman image inspect "$BMC_MOCK_IMAGE" --format '{{.Id}}' >/tmp/bmc-image-id
install -d -m 0755 /etc/vm
cat /tmp/bmc-defaults /tmp/bmc-image.env >/etc/vm/bmc-defaults
install -m 0644 /tmp/bmc-image-id /etc/vm/bmc-image-id
install -m 0755 /tmp/bmc-first-boot /usr/local/libexec/vm-first-boot
rm -f /tmp/bmc-mock.tar /tmp/bmc-mock.tar.sha256 /tmp/bmc-image.env /tmp/bmc-image-id /tmp/bmc-defaults /tmp/bmc-first-boot

# Child builds and final VMs must see their own NoCloud instance identity.
cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
