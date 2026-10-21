<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Labs, stacks, images, and networks

A **lab** is the environment you are trying to reproduce: machines, services,
network segments, and their connections. A **stack** is one host-local YAML
slice of that environment.

| Resource | What it represents | Lifetime |
| --- | --- | --- |
| Image | Reusable operating system or service base | Retained after stack teardown |
| Machine | A VM with its own writable disk | Retained by stop; removed by teardown |
| Network | A private Ethernet segment | Owned by its creating stack or operator |
| Named volume | Persistent block storage | Retained by ordinary stack teardown |
| Publication | Host-loopback TCP listener for a VM service | Remembered across machine restarts |

## Networking is explicit

A managed lab network carries Ethernet frames. Creating one does not supply
DHCP, routing, DNS, or NAT. Those services can run in appliance VMs, as shown in
[Your first lab](../../GETTING_STARTED.md).

`allow_egress` adds a separate host-provided egress path to a machine.
[Port publishing](publish-ports.md) uses that path; it does not discover an
address on the private lab segment.

## Ownership controls cleanup

Stacks own the resources they create. Let the stack create its declared
networks rather than creating identically named imperative networks first.
Use `stack stop` to retain machines and disks, and `stack down` when the lab's
machines and their writable disks can be removed.

## Multiple hosts remain explicit

Each host runs its own stacks. You place architecture-native workloads on the
appropriate host and pair selected networks when they need to share a segment.
vmctl does not schedule machines across hosts or synchronize stack files.

Read the [lab model](../lab-model.md) and
[cross-host network guide](../cross-node-networks.md) for the full boundary.
