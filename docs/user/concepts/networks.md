<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Networks

A managed network is an Ethernet segment connecting VM network interfaces.
A VM can join multiple networks to participate in different parts of a lab.

## Connectivity and services

Networks carry Ethernet traffic. Services such as DHCP, DNS, and routing are
provided explicitly, usually by appliance VMs in the lab.

A stack can create its own networks or use existing networks. Networks owned
outside the stack retain their independent lifetime.

## Access beyond the lab

Host-provided egress gives a VM a separate path out of the lab.
[Port publishing](../publish-ports.md) makes a guest service accessible on the
host. These features are separate from the lab's managed networks.

You can [link a network to a host interface](../../network-links.md) or
[pair networks across hosts](../../cross-node-networks.md). Pairing extends
Ethernet connectivity while each host continues to manage its own resources.

See [Your first lab](../../../GETTING_STARTED.md) for a complete network with
appliance services.
