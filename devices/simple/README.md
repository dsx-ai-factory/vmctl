<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Simple broadcast interrupt device

This is the minimal device used by the core [integration tests](../../integration/tests/devices).
Its Go model runs inside QEMU through `pkg/device/native`. Core supplies peer
membership, messaging, authentication and reconnection. There is no payload
protocol or guest runtime component.

The guest sees experimental PCI ID `1234:11f0`, a 4 KiB BAR0, and a level INTx
interrupt. Registers require aligned 64-bit little-endian accesses:

| Offset | Register | Write | Read |
| --- | --- | --- | --- |
| `0x00` | `SEND` | Any value attempts one notification to every authorized peer. | Number of peers that queued the last broadcast locally. |
| `0x08` | `RECEIVE` | Ignored. | Returns 1 if an interrupt is pending and clears it; otherwise 0. |

Notifications received before acknowledgement may coalesce. They carry no
payload, sender identity, delivery acknowledgement or exact event count to the
guest. A queued send is not a delivery guarantee; offline or full peers are
skipped independently. Unrecognized reads return zero and writes are ignored.
Reset clears local state; queued or in-flight notifications may reassert IRQ.

The model broadcasts to all peers supplied by core, regardless of role. The
current declaration/binding implementation permits two exclusive ports,
`left` and `right`. Multi-peer broadcast is covered by the model's unit tests;
the VM acceptance test uses two attachments without changing the stack schema.
