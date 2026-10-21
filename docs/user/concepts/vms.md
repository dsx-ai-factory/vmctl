<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# VMs

A VM is a virtual machine with its own CPU, memory, and system disk. It runs a
guest operating system and can attach to [networks](networks.md),
[devices](devices.md), and additional [volumes](volumes.md).

## Familiar container concepts

If you have used containers, many vmctl concepts will feel familiar:

| Container concept | vmctl equivalent |
| --- | --- |
| Image | A reusable image that provides the starting disk contents. |
| Container instance | A VM created from an image, with its own writable state. |
| Named volume | Storage that survives removal of the instance. |
| Container network | A named network connecting instances. |
| Compose application | A stack describing related instances and their resources. |

The workflow is similar: build or pull an image, create instances, connect their
resources, and manage them together. These are conceptual parallels; each
resource's page explains vmctl's behavior.

## Images and writable disks

A VM starts from a reusable [image](images.md). Each VM has its own writable
system disk, so changes inside one VM do not change the image or other VMs.

Stopping a VM preserves its disk. Removing the VM deletes that disk and its
contents. Named volumes have a separate lifetime and survive machine removal.

## VMs in a stack

A [stack](stacks.md) groups VMs and their resources on one host. It lets you manage them as
a unit. A lab can span multiple stacks and hosts; you choose where each stack
runs.

Start with [Your first VM](../first-vm.md), then
[Manage a stack](../manage-stacks.md).
