<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo local DPF lab

[`examples/nico-local`](../examples/nico-local) is the NICo/DPF exemplar.
It replaces the retired non-DPF example. The supported deployment runs on
native ARM64/KVM with a prepared control plane, an FRR ToR, and three modeled
systems, each containing a tenant host, DPU, and two BMCs. Emulation is not
part of this deployment.

## Hardware and software boundary

The lab uses the unified mlx5 device, vendor DOCA OVS, stock HBN 3.4.0, and
the unchanged vendor OVS CNI. Native HBN/NVUE/FRR own routing; NICo owns the
flavor, DPF/SFC own service chains, and Argo owns their workloads. The DPU
image excludes the legacy NVUE mock, OVSDB translator, software packet-BAR
backend, and synthetic host/VF links.

Hosts and DPUs begin with empty disks. Native agents perform discovery and
cluster enrollment. Host firmware chainloads NICo's unchanged ARM iPXE NBP;
NICo selects Scout, imaging, or tenant boot. DPF's Redfish update selects the
BFB and configuration, and the BMC boots installer media once. The installer
writes the DPU OS, which consumes DPF's seed at boot.

The example's [hardware adapters](../examples/nico-local/src/) model missing
hardware/firmware or preserve protocol reachability. They do not fabricate
joins, controller status, or installer success. The allowed downstream source
patches are documented with [bmc-mock](../library/bmc/bmc-mock/README.md).
BMC power requests are restricted to the stack-declared target through the
calling guest's vsock identity.

## Images and execution

The reusable NICo images live under [`library/nico`](../library/nico).
Architecture-native DPF control-plane images install the operator, CRDs, and
prerequisites; first boot supplies site topology and activates DPF. The lab
recipe includes HBN configuration and stock CNI packaging. Service-chain and
device discovery use upstream DPF charts; the former custom hardware chart
is no longer part of the deployment. PXE library variants remain separate library artifacts.

Use the installed `vm` client matching the host daemon. Build, stock CNI
prerequisites, topology, provisioning, and cleanup instructions are in the
[example README](../examples/nico-local/README.md). Existing `nico-local-dpf`
VM, network, and image names are retained; the source directory is now
`examples/nico-local`.

These images contain disposable lab credentials and development control-plane
state. Use them only on trusted test networks.

## Acceptance

The example's `test.sh` runs local regressions, fresh provisioning,
firmware/media checks, Redfish power control, tenant traffic, and control-plane
restart recovery. Native fresh-build acceptance for the updated upstream pin
is still pending. Results from the retired non-DPF lab do not validate this
DPF deployment, and earlier retained-lab forwarding results do not establish
fresh provisioning success.

The modeled hardware does not establish physical BlueField firmware, DMA,
offload performance, or bare-metal sanitization fidelity. This remains library
and example development, outside the core vm release gate.
