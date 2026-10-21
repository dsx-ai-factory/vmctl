<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# vmctl Documentation

**vmctl is Docker for VMs.**

Rack-scale software and distributed operating systems need more than a single
process to develop and test. vmctl brings those environments to your machine
with a familiar workflow: define a topology, bring it up, inspect it, and share it.

The goal is to make an entire datacenter deployable locally—from the BMCs
managing your compute nodes to the ASICs inside your switches.

## Get started

[Prepare your host](components/core/docs/user/installation.md), then
[run your first VM](components/core/docs/user/first-vm.md). Continue with
[Your first lab](components/core/GETTING_STARTED.md) to connect multiple machines.

## Understand the resources

A [VM](components/core/docs/user/concepts/vms.md) runs from a reusable
[image](components/core/docs/user/concepts/images.md) and connects to
[networks](components/core/docs/user/concepts/networks.md),
[devices](components/core/docs/user/concepts/devices.md), and persistent
[volumes](components/core/docs/user/concepts/volumes.md).
A [stack](components/core/docs/user/concepts/stacks.md) brings these resources
together on a host.

If you know containers, the workflow will feel familiar: build an image,
create instances, connect their resources, and manage the group as a stack.

## Build your lab

Use the [Stack YAML reference](components/core/docs/stack-file-specification.md)
when writing a stack. See [compatibility and support](components/core/docs/compatibility.md)
for host requirements, and [troubleshooting](components/core/docs/user/troubleshooting.md)
for diagnosing problems.

Reusable components and complete labs live in
[vmctl-library](https://github.com/NVIDIA-dev/vmctl-library) and
[vmctl-examples](https://github.com/NVIDIA-dev/vmctl-examples).

```{toctree}
:hidden:
:maxdepth: 3

components/index
```
