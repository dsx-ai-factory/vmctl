<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Use vmctl to build a lab

vmctl builds reusable machine images and runs local VM labs described in YAML.
A stack brings related machines and networks up together and provides a single
place to inspect or remove them.

Browse the examples for ideas about what a lab can model. Read the
[concepts](concepts/vms.md) to decide which resources fit the behavior you want
to explore. The guides then help you run, inspect, and change that environment.

Start with [installation and host setup](installation.md), then
[run one VM](first-vm.md). Once that works, follow
[Your first lab](../../GETTING_STARTED.md) to add DHCP, routing, and a private
network shared by several machines.

| Task | Guide |
| --- | --- |
| Validate, start, inspect, stop, or remove a stack | [Manage a stack](manage-stacks.md) |
| Reach a VM's web server from the host | [Publish a port](publish-ports.md) |
| Build an image and reuse cached layers | [Build and reuse images](build-images.md) |
| Understand resource ownership and networking | [VMs and related resources](concepts/vms.md) |
| Investigate startup or connectivity failures | [Troubleshooting](troubleshooting.md) |

These instructions use the installed `vm` command. Run example commands from
the core repository root unless a page says otherwise. Complete product labs
and reusable product components have their own documentation sections.

The project is pre-release; the examples describe their tested scope.
