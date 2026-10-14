#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
# Run as root inside each DPU, between test batches, after prior cleanup ends.
# Restore the attachment configured by the repository native-ovs initializer.
test -d /sys/bus/pci/devices/0000:03:00.0
ovs-vsctl --timeout=15 br-exists br-sfc
ovs-vsctl --timeout=15 --may-exist add-port br-sfc p0 \
  -- set Interface p0 type=dpdk mtu_request=9100 \
  options:dpdk-devargs=0000:03:00.0,dv_xmeta_en=4,dv_flow_en=2,probe_opt_en=1 \
  -- set Port p0 external_ids:dpf-type=physical
for attempt in {1..30}; do
  port=$(ovs-vsctl --timeout=5 get Interface p0 ofport)
  port_error=$(ovs-vsctl --timeout=5 get Interface p0 error)
  if [[ $port =~ ^[0-9]+$ ]] && (( port > 0 )) && [[ $port_error == '[]' || $port_error == '""' ]]; then
    echo "p0 ready on br-sfc (OpenFlow port $port)"
    exit 0
  fi
  sleep 1
done
printf 'p0 attachment failed: ofport=%s error=%s\n' "$port" "$port_error" >&2
exit 1
