#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

configure_runtime=${VM_NICO_CONFIGURE_RUNTIME_COMMAND:-/usr/local/libexec/vm-nico-configure-runtime}
configure_topology=${VM_NICO_CONFIGURE_TOPOLOGY_COMMAND:-/usr/local/libexec/vm-nico-configure-topology}
deps_first_boot=${VM_NICO_DEPS_FIRST_BOOT_COMMAND:-/usr/local/libexec/vm-nico-deps-first-boot}
refresh_certificates=${VM_NICO_REFRESH_CERTIFICATES_COMMAND:-/usr/local/libexec/vm-nico-refresh-certificates}
microk8s=${VM_NICO_MICROK8S_COMMAND:-/snap/bin/microk8s}
systemctl_command=${VM_NICO_SYSTEMCTL_COMMAND:-systemctl}
ready_file=${VM_NICO_READY_FILE:-/run/vm-nico-control-plane-ready}
serial_device=${VM_NICO_SERIAL_DEVICE:-/dev/console}

startup_error() {
  if ! printf "%s\n" "VM-NICO-CONTROL-PLANE/1 ERROR" >"$serial_device"; then
    echo "warning: failed to report NICo control-plane ERROR status to $serial_device" >&2
  fi
}

trap startup_error EXIT

"$configure_runtime"
# Replace MicroK8s' dynamic-IP certificate identity before Docker, Calico, and
# NICo add addresses that would otherwise make the apiserver kicker restart
# kubelite during topology rollout.
"$refresh_certificates"
"$deps_first_boot"

# Certificate refresh restarts MicroK8s, which restarts Vault in a sealed state.
# Unseal it before the topology rollout waits for nico-api, because nico-api
# requires Vault during startup.
timeout --foreground 970 "$systemctl_command" restart \
  vm-nico-vault-unseal.service
"$configure_topology"
timeout --foreground 900 "$microk8s" kubectl rollout status \
  deployment/nico-api -n nico-system --timeout=900s
timeout --foreground 900 "$microk8s" kubectl rollout status \
  deployment/nico-rest-api -n nico-rest --timeout=900s

: >"$ready_file"
if ! printf "%s\n" "VM-NICO-CONTROL-PLANE/1 READY" >"$serial_device"; then
  echo "warning: failed to report NICo control-plane READY status to $serial_device" >&2
fi
trap - EXIT
