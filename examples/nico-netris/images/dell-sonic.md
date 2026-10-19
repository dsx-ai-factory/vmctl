<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Dell SONiC switch image

One reusable Dell Enterprise SONiC virtual-switch image supplies ToR-1 and
ToR-2. The exact vendor virtual image, release, checksum, architecture, firmware,
disk format, NIC model, and resource requirements are required build inputs.
Do not substitute community SONiC while claiming Dell image acceptance.

## Contents and construction

Use the vendor disk as the source artifact through a supported `vm` image
workflow. Preserve its NOS, virtual switch platform, and vendor-supported
dataplane. Install a pinned, compatible Netris switch agent using the supported
Dell onboarding procedure. If enrollment is inseparable from installation,
perform that step at runtime and never save the enrolled disk as the base image.

The initial planning allowance is 4 vCPUs, 8 GiB RAM, and 32 GiB disk per switch;
these are unqualified lab estimates and must be replaced by the selected image's
requirements. Architecture is expected to be amd64 but must be verified.
Do not assume cloud-init, virtio, or generic Ubuntu SSH injection works in SONiC.

## Deployment interfaces

ToR-1 needs a management interface, four DPU-facing data ports, an inter-switch
port, and a provisioning-service port. ToR-2 needs management, an inter-switch
port, and a storage port. Preserve any fixed port count required by the virtual
platform. Identify management versus data ports explicitly and record the
mapping from VM NIC/MAC to SONiC Ethernet interface.

Runtime inputs are switch identity, management addressing, controller endpoint,
enrollment material, and inventory/port assignments. Netris owns fabric ASN,
loopbacks, underlay, EVPN, VRFs, VNIs, VLANs, and storage attachment. No site or
tenant configuration is baked into the reusable image. The DPU-facing design
must accommodate existing HBN BGP/EVPN and its MTU requirements.

## Readiness and qualification

Image readiness means authenticated administration works and the NOS and virtual
dataplane services are healthy. It must not require connected DPUs or a tenant.
Deployment acceptance additionally requires both agents registered, expected
ports present, BGP/EVPN convergence, and bidirectional packet forwarding.
Verify type-5 route interoperability, route-target policy, VXLAN encapsulation,
and effective MTU using real traffic. An operational CLI is insufficient.

Before implementing the recipe, resolve vendor image access, redistribution
terms, Netris version compatibility, virtual-platform forwarding support, and
the supported `vm` ingestion/bootstrap path. Report a missing `vm` capability
instead of launching QEMU or modifying disks outside its workflow.

Reference: [Netris Dell SONiC onboarding](https://www.netris.ai/docs/en/latest/Dell-SONiC-Switch-initial-setup.html).
