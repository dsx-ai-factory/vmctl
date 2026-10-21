<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Standalone device topology

This device is developed and tested independently of the DPF example. One
logical device has a host client, a DPU client, and a DPU server attachment.
The client attachments have independent PCI registers, queues, and DMA spaces.
The server connects the DPU backend to their shared device configuration.

## Approved stack shape

The following is the exact device-related shape approved for stack version
0.5. Existing image, CPU, memory, and networking fields are omitted here.
`devices` at the document root owns the logical device. Each entry under
`vms.<name>.devices` owns one attachment to a distinct named device port.

```yaml
version: "0.5"
devices:
  nic:
    build: ./cmd/mlx5-device
vms:
  host:
    devices:
      nic:
        source: nic
        port: host
  dpu:
    devices:
      nic-client:
        source: nic
        port: dpu
      nic-server:
        source: nic
        port: server
```

This uses the existing stack 0.5 schema. The DPU has two PCI attachments to
separate device ports; each port has exactly one attachment owner. The three
ports belong to one logical device in one vm daemon catalog.

This shape was approved for the standalone host/DPU stack. See the executable
[acceptance workflow](standalone/README.md).

## State and ownership

Client/server attachment roles are independent of the device privilege mode.
The server attachment's firmware worker is the authority for persistent
configuration in `VMD.FS()`. It authenticates requests using attachment identity
from the device transport. Host and DPU clients query the same mode. In
zero-trust mode the host cannot change it. The guest systemd service queries
this state; it does not own a separate database.

Mode survives service restart and client-function reset. Missing or corrupt
initialized state is an error. Configuration changes are durable before success
is acknowledged and carry a generation to reject stale concurrent writes.
Official MFT tools use the native PCI management path to that same authority.

The host PF supports up to 32 VFs. The DPU client exposes native remote host
representors and up to 63 Ethernet SFs through the stock mlx5 driver. Host
packets travel directly to the DPU client's firmware switch and representor
queues. Software OVS owns forwarding policy. For the native `mlx5-direct`
topology, the [bridge fixture](standalone/bridge.yaml) also checks untagged
Linux-bridge forwarding with both DPU PFs in switchdev mode. VLAN insertion
remains unsupported. The legacy DPU server's packet BAR and guest service
provide the separate external uplink TAP.

```mermaid
flowchart LR
    H[Host PF and VFs] <-->|PCI DMA and MSI-X| N[Host mlx5 model]
    N <-->|Authenticated frames| C[DPU mlx5 model]
    C <-->|PCI DMA and MSI-X| R[Native host and SF representors]
    R <--> L[DPU software OVS]
    L <--> P[Network peers]
    C <-->|Uplink frames| S[DPU server attachment]
    S <--> B[mlx5-backend service and uplink TAP]
    N <-->|Management requests| S
    C <-->|Management requests| S
    S <--> F[Device-owned firmware state]
```

Host and DPU client control requests reach the same server authority. The
server role remains a distinct attachment in the same DPU guest. RDMA and
DOCA/DPDK device discovery are not implemented by this Ethernet checkpoint.
