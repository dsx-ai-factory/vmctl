#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

configured_marker=${VM_NICO_HOST_CONFIGURED_MARKER:-/var/lib/vm-nico-local-host/configured}
ready_marker=${VM_NICO_HOST_READY_MARKER:-/run/vm-nico-local-host-ready}
environment_file=${VM_NICO_HOST_ENVIRONMENT_FILE:-/etc/vm/environment}
generated_netplan=${VM_NICO_HOST_GENERATED_NETPLAN:-/etc/netplan/50-vm-library.yaml}
netplan_binary=${VM_NICO_HOST_NETPLAN_BINARY:-netplan}
ip_binary=${VM_NICO_HOST_IP_BINARY:-ip}

[ -f "$configured_marker" ] || exit 0
. "$environment_file"
: "${ENDPOINT_ADDRESS:?ENDPOINT_ADDRESS is required}"

# The config drive remains attached after first boot, so cloud-init recreates
# the generic DHCP netplan on every reboot. Remove it and re-apply the
# persistent NICo host configuration before advertising readiness.
rm -f -- "$generated_netplan"
"$netplan_binary" apply
"$ip_binary" -4 -o address show dev host0 |
  grep -F "inet ${ENDPOINT_ADDRESS%/*}/" >/dev/null

install -d -m 0755 "$(dirname -- "$ready_marker")"
install -m 0644 /dev/null "$ready_marker"
