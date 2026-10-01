<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Software OVSDB adapter

Native SFC requests DPDK ports; the emulated DPU uses Linux `system` ports.
The adapter translates Interface insertions for modeled VF veths, native mlx5
uplinks, and native SF representors. VF ownership comes from real netlink
identity and the `nico-vf-link:dpu:WIRE:PF:VF` alias. Uplinks and SFs are
verified using their driver and physical port identity; SFs also match the
PCI bus/function encoded in SFC's name.

SF lookup works before and after udev renames the representor. The requested
name stays unchanged so SFC and HBN can query it after the rename. Native
uplink and SF DPDK options are cleared when selecting the Linux provider.
Foreign devices and other transactions retain native behavior; lookup errors
fail the request. Existing DPDK rows require one-time repair when upgrading a
running deployment. The CNI adapter cannot cover SFC's direct OVSDB path.

The DPU image owns `nico-local-ovsdb-proxy.service` and its private socket
directory. The [hardware chart](../dpu-hardware-chart/README.md) mounts it into
unchanged SFC, alongside read-only native OVS access. OpenFlow uses a direct
pathname symlink, not another proxy. `RuntimeDirectoryPreserve=yes` preserves
directory mounts across restarts; the native host database socket is untouched.

## Checks

```sh
go test -buildvcs=false -race ./examples/nico-local-dpf/src/ovsdb-proxy
```

Run [guest.sh](../../tests/ovsdb-proxy/guest.sh) with `PATH_TO_ARM_BINARY` as
root in a lab DPU guest. It creates a private namespace/native OVS instance,
tests port lifecycle, adapter/database restarts and foreign-device rejection,
then removes its processes/namespace while retaining logs. It does not edit
the deployed database or constitute an upstream HBN pass.
