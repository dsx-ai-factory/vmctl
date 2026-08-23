#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_INTEGRATION_STATE_DIR:?VM_INTEGRATION_STATE_DIR is required}"
readonly TEST_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly VM_BINARY="${VM_INTEGRATION_VM_BINARY:-/usr/local/bin/vm}"

"$VM_BINARY" --state-dir "$VM_INTEGRATION_STATE_DIR" \
  stack ps -f "$TEST_DIR/vm.yaml"
"$VM_BINARY" --state-dir "$VM_INTEGRATION_STATE_DIR" shell workload -- \
  sh -ceu '. /etc/os-release; test "$VERSION_ID" = 26.04; systemctl is-active --quiet vm-vsock-ssh.service'
"$VM_BINARY" --state-dir "$VM_INTEGRATION_STATE_DIR" shell dhcp-server -- \
  sh -ceu "sudo grep -Fiq '02:00:00:77:00:10' /var/lib/misc/dnsmasq.leases; getent ahostsv4 archive.ubuntu.com >/dev/null"
"$VM_BINARY" --state-dir "$VM_INTEGRATION_STATE_DIR" shell pxe-server -- \
  sudo grep -Fq 'GET /ubuntu-26.04-live-server-amd64.iso' /var/log/nginx/access.log

printf 'simple-pxe installed and booted its workload from disk.\n'
