<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# DPU target and operating system images

Two ARM64 DPU VMs retain the existing NICo/DPF provisioning and modeled mlx5
hardware path. Each DPU serves one compute host and connects both native uplinks
to separate ports on ToR-1.

## Artifacts and resources

Reuse the [blank DPU target](../../nico-local/dpu-target/build/Image.pkr.hcl)
and [DPU OS recipe](../../nico-local/dpu/build/Image.pkr.hcl). Both target and
installed OS disks are 32 GiB. Allocate 8 vCPUs and 12 GiB RAM per running DPU,
matching the current DPF stack. Run native ARM64/KVM.

Preserve the pinned vendor DOCA OVS, stock HBN, unchanged vendor CNI, native
agents, and existing hardware accommodations. Deliver the OS through the
existing BFB/Redfish install flow. Do not pre-enroll the image or bake in tenant
VRFs, routes, certificates, or controller credentials.

## Interfaces and ownership

Keep the OOB and required isolated bootstrap links from the modeled device
topology. The host function belongs only to the paired compute VM. `p0` and
`p1` terminate on independent ToR-1 ports; neither bypasses the SONiC fabric.
Preserve hardware MTU 9216 and validate the effective tenant MTU end to end.

NICo/DPF/HBN retain DPU networking ownership for the initial design. Netris's
documented DPU agent workflow is a separate integration option and must not be
added until overlapping reconciliation responsibilities have been resolved.

## Readiness and acceptance

An empty target is ready for installation, not for SSH or tenant forwarding.
After provisioning, require DPF readiness, native HBN/CNI services, discovered
uplinks, and expected BGP/EVPN peers. Validate allocated tenant routes and actual
compute-to-storage forwarding separately. Exercise route withdrawal and return
without restarting the other DPU or switches.

SONiC peer policy, route targets, VNI handling, and service route import/export
remain interoperability gates. Firmware and device modeling do not establish
physical BlueField offload performance or security-group enforcement.
