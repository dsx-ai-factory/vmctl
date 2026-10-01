#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_LIBRARY_TEST_VM_BINARY:?VM_LIBRARY_TEST_VM_BINARY is required}"
: "${VM_LIBRARY_TEST_STATE_DIR:?VM_LIBRARY_TEST_STATE_DIR is required}"
: "${VM_LIBRARY_TEST_HELPERS:?VM_LIBRARY_TEST_HELPERS is required}"

# shellcheck source=/dev/null
. "$VM_LIBRARY_TEST_HELPERS"

vm() {
  "$VM_LIBRARY_TEST_VM_BINARY" --state-dir "$VM_LIBRARY_TEST_STATE_DIR" "$@"
}

library_test_task 'validate DPU image layers' \
  validate_library_image_layers library/dpu:latest 2 'DPU image'
library_test_task 'wait for DPU SSH-over-vsock service' \
  wait_for_guest_service dpu vm-vsock-ssh.service
library_test_task 'wait for DPU Open vSwitch service' \
  wait_for_guest_service dpu openvswitch-switch
library_test_task 'validate DPU software and configuration' vm shell dpu -- sh -ceu '
  . /etc/os-release
  test "$VERSION_ID" = 24.04
  test "$(uname -m)" = aarch64
  expected_kernel=$(sed -n "s/^kernel=//p" /usr/share/vm/dpu-driver)
  test "$(uname -r)" = "$expected_kernel"
  case "$(modinfo -F filename mlx5_core)" in
    */updates/dkms/*) ;;
    *) echo "DPU booted the stock mlx5 driver" >&2; exit 1 ;;
  esac
  test "$(dpkg-query -W -f="\${Version}" mlnx-ofed-kernel-dkms)" = 25.10.OFED.25.10.3.1.8.1-1
  # Software SFs and native DOCA telemetry need these kernel interfaces.
  modinfo rdma_rxe >/dev/null
  test ! -d /sys/module/mlx5_ib
  . /etc/infiniband/openib.conf
  test "$MLX5_LOAD" = no
  modprobe -n mlx5_ib | grep -F "install /bin/false" >/dev/null
  systemctl is-enabled --quiet vm-dpu-mst.service
  test -d /sys/class/fwctl
  command -v podman
  command -v ovs-vsctl
  command -v openssl
  command -v nico-hardware-shim
  command -v flint
  command -v mlx5-backend
  test -x /opt/mlx5-ovs/bin/ovs-vswitchd
  test -e /opt/mlx5-ovs/vswitch.ovsschema
  systemctl cat mlx5-backend.service mlx5-ovs.service mlx5-ovsdb.service >/dev/null
  test -e /dev/mst/mt41692_pciconf0
  DPU_FACTORY_MAC=02:00:00:01:00:02 \
    flint -d /dev/mst/mt41692_pciconf0 q full | \
    grep -F "Description: BlueField-3 DPU" >/dev/null
  systemctl cat nico-hardware-shim.service >/dev/null
  systemctl cat vm-nico-dpu-agent.service >/dev/null
  systemctl cat vm-nico-dhcp-server.service >/dev/null
  test -d /var/lib/hbn/var/support/forge-dhcp
  test -e /usr/lib/aarch64-linux-gnu/libtss2-esys.so.0
  test -e /usr/lib/aarch64-linux-gnu/libtss2-tctildr.so.0
'
