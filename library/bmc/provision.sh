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

# A derived deployment supplies the bmc-mock image, hardware profile, role,
# identity, and topology before enabling the service.

# Child builds and final VMs must see their own NoCloud instance identity.
cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
