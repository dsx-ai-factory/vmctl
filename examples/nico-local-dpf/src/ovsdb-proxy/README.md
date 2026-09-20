<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Modeled VF OVSDB adapter

Native SFC inserts VF ports as `dpdk`; modeled kernel veths need `system`.
This shim changes only that field on Interface insertions whose real netlink
name/type and `nico-vf-link:dpu:WIRE:PF:VF` alias prove modeled ownership.
Foreign devices and all other transactions retain native behavior; lookup
errors fail the request. No ports, routes, readiness or repair loops are invented.
The CNI adapter cannot cover SFC's direct OVSDB path.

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
