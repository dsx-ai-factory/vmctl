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

No fields are added, moved, or renamed. The validation permits
up to two native attachments in one VM. ABI 2 device declarations support
two or three distinct ports. A port continues to have exactly one attachment owner. Existing single-attachment stacks and
two-port devices retain their behavior and require no YAML migration. The
initial three-port topology is local to one vm daemon; cross-catalog pairing
remains a two-port workflow until separately implemented.

This shape was approved for the standalone host/DPU stack. See the executable
[acceptance workflow](standalone/README.md).

## State and ownership

Client/server attachment roles are independent of the device privilege mode.
The backend is the single authority for persistent device configuration, and
must authorize requests using the attachment identity supplied by the device
transport, never an identity claimed in guest request bytes. Host and DPU
clients query the same mode. In zero-trust mode the host cannot change it.

Mode survives daemon restart and client-function reset. Volatile command queues
remain local to their functions. Backend initialization explicitly selects the
initial mode; missing or corrupt state during ordinary startup is an error.
Mode changes are durable before success is acknowledged. Configuration updates
carry a generation to reject stale writes from concurrent clients.

The DPU backend owns Linux-facing packet interfaces and persistent control
state. Native routing and service-chain software can own forwarding policy.
Stock mlx5 queues, MSI-X, two host VFs, and a function-tagged packet transport
now connect the host driver to DPU TAPs. Standalone tests prove forwarding
through DPU Linux bridges, including VF isolation and recreation. Vendor
management-tool compatibility and native BlueField representor semantics remain
separate work.

```mermaid
flowchart LR
    H[Host PF and two VFs] <-->|PCI DMA and MSI-X| N[Native mlx5 model]
    N <-->|Authenticated function-tagged frames| S[DPU server attachment]
    S <--> B[mlx5-backend systemd service]
    B <--> T[Separate PF and VF TAPs]
    T <--> L[DPU Linux forwarding]
    L <--> P[Isolated network peers]
    C[DPU client attachment] <-->|Control requests| S
```

Host and DPU client control requests reach the same server authority. The
server role remains a distinct attachment in the same DPU guest.
