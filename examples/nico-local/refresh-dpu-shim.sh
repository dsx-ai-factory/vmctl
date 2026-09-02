#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
shim_source=$repo_root/library/dpu/shims
agent_service_source=$repo_root/library/dpu
shim_build_dir=$repo_root/build/linux-arm64
shim_binary=$shim_build_dir/nico-hardware-shim
flint_binary=$shim_build_dir/nico-flint
shim_service=$shim_source/nvue/nico-hardware-shim.service
pull_policy=$example_dir/dpu/configure-container-pull-policy.sh

"$shim_source/build-arm64.sh" "$shim_build_dir"
[ -x "$shim_binary" ] && [ -x "$flint_binary" ] || {
  echo "NICo DPU boundary binaries are missing" >&2
  echo "shim: $shim_binary" >&2
  echo "flint: $flint_binary" >&2
  exit 1
}

[ "$#" -gt 0 ] || set -- 1 2 3
for number in "$@"; do
  case "$number" in
    1|2|3) ;;
    *) echo "DPU number must be 1, 2, or 3: $number" >&2; exit 1 ;;
  esac
  machine="nico-local-dpu-$number"
  guest_arch=$(
    "$VM_BIN" --state-dir "$STATE_DIR" shell "$machine" -- uname -m
  )
  [ "$guest_arch" = "aarch64" ] || {
    echo "$machine is $guest_arch; refusing to install the aarch64 DPU boundary" >&2
    echo "recreate the DPU from the current nico-local stack before refreshing it" >&2
    exit 1
  }
  if ! "$VM_BIN" --state-dir "$STATE_DIR" shell "$machine" -- sh -ec '
    test ! -e /usr/local/bin/nico-dpu-bootstrap
    sudo -n test -x /opt/forge/forge-scout
    test -f /var/lib/vm-nico-scout/completed
    ! systemctl cat nico-dpu-bootstrap.service >/dev/null 2>&1
    ! systemctl cat vm-nico-scout.service >/dev/null 2>&1
    systemctl cat vm-nico-dpu-scout.service >/dev/null
  '; then
    echo "$machine does not use the current Scout-first enrollment image" >&2
    echo "recreate it before refreshing the current DPU hardware boundary" >&2
    exit 1
  fi
  tar -cf - \
      -C "$(dirname "$shim_binary")" "$(basename "$shim_binary")" \
      -C "$(dirname "$flint_binary")" "$(basename "$flint_binary")" \
      -C "$(dirname "$shim_service")" "$(basename "$shim_service")" \
      -C "$(dirname "$pull_policy")" "$(basename "$pull_policy")" \
      -C "$agent_service_source" \
      vm-nico-dpu-agent.service vm-nico-dhcp-server.service |
    "$VM_BIN" --state-dir "$STATE_DIR" shell "$machine" -- sudo sh -ceu '
    staged=$(mktemp -d /tmp/nico-dpu-refresh.XXXXXX)
    trap '\''rm -rf "$staged"'\'' 0 HUP INT TERM
    tar -C "$staged" -xf -
    install -m 0755 "$staged/nico-hardware-shim" /usr/local/bin/nico-hardware-shim
    install -m 0755 "$staged/nico-flint" /usr/local/bin/flint
    install -m 0644 "$staged/nico-hardware-shim.service" /etc/systemd/system/nico-hardware-shim.service
    install -m 0644 "$staged/vm-nico-dpu-agent.service" /etc/systemd/system/vm-nico-dpu-agent.service
    install -m 0644 "$staged/vm-nico-dhcp-server.service" /etc/systemd/system/vm-nico-dhcp-server.service
    "$staged/configure-container-pull-policy.sh" \
      /etc/systemd/system/vm-nico-dpu-agent.service \
      /etc/systemd/system/vm-nico-dhcp-server.service
    grep -q "^NICO_DNS_ADDRESSES=" /etc/vm/environment || {
      echo "NICO_DNS_ADDRESSES is missing from the DPU cloud-init environment" >&2
      exit 1
    }
    # The reduced shim persists only its applied VLAN/VNI projection. Remove
    # the obsolete revision-database document; the simultaneously restarted
    # real agent immediately submits its complete current intent again.
    rm -f /var/lib/nico-hardware-shim/state.json
    systemctl daemon-reload
    systemctl enable --now nico-hardware-shim.service
    systemctl restart nico-hardware-shim.service vm-nico-dpu-agent.service
    for attempt in $(seq 1 60); do
      if systemctl is-active --quiet nico-hardware-shim.service &&
         systemctl is-active --quiet vm-nico-dpu-agent.service; then
        exit 0
      fi
      sleep 1
    done
    systemctl status --no-pager nico-hardware-shim.service vm-nico-dpu-agent.service >&2
    exit 1
  '
  echo "refreshed in-tree Go DPU shims in $machine"
done
