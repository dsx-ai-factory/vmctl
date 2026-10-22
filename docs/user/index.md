<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Choose a lab

vmctl gives machines private Ethernet networks. It does not automatically add
services such as DHCP, routing, DNS, or network boot; you can build those into
the lab as VMs. This lets you explore how networking services work with the
machines and emulated hardware they support.

## Getting started labs

Start with a small lab, then add network boot, hardware management, or a larger
software stack:

- [Getting started with vmctl](../../GETTING_STARTED.md) — Build a small private
  network with DHCP and NAT, then connect an Ubuntu VM.
- [Four-VM PXE lab](../../examples/simple-pxe/README.md) — Add DHCP and PXE
  services, then install an Ubuntu workload over the network.
- [BMC and Redfish lab](../../examples/bmc-redfish/README.md) — Explore
  out-of-band management and automated provisioning from inventory through
  network installation and boot.
- [Extend a lab with MicroK8s](../../examples/microk8s/README.md) — Turn an
  Ubuntu VM into a single-node Kubernetes host, deploy nginx, and reach it
  through a published port.

## Production hardware management stacks

These larger examples combine services, management controllers, and emulated
hardware to model rack-scale workflows:

- [NICo local lab](../../examples/nico-local/README.md) — Explore discovery,
  provisioning, and tenant allocation across a control plane, switch, compute
  systems, DPUs, and management controllers.
- [DPF lab](../../examples/dpf/README.md) — Follow DPF provisioning and DPU
  software management across management and DPU clusters.

Run example commands from the core repository root unless a page says
otherwise. They use the installed `vm` command. The project is pre-release; each
example describes its tested scope.
