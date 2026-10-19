<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Compute target and operating system images

Two compute VMs use identical image artifacts with distinct hardware identities.
Each host connects exclusively through its paired modeled mlx5 DPU host function;
there is no tenant or management virtio NIC that bypasses the DPU.

## Artifacts and resources

Reuse the [blank host target recipe](../../nico-local/host/build/Image.pkr.hcl)
and derive the installed OS from the
[host OS recipe](../../nico-local/host-os/build/Image.pkr.hcl).
The target is a 20 GiB disk; the OS payload is built separately and installed
through NICo. Start with native ARM64/KVM, 8 vCPUs and 32 GiB RAM per host,
matching the current DPF stack. Smaller lab allocations need qualification.

The installed OS uses the existing architecture-matched Ubuntu library parent
and includes `nfs-common` plus ordinary route and connectivity diagnostics.
Do not bake in a tenant address, NFS credential, mount, VNI, or allocated machine
identity. Preserve the native Scout discovery and NICo boot flow.

## Deployment and checks

The stack supplies stable, unique machine identity and the paired mlx5 device
and BMC power target. NICo provisions the OS and tenant networking. Configure
the NFSv4 mount only after allocation, using the storage tenant address and an
explicit export path. Do not route this mount over a management address.

An empty target has no SSH readiness until provisioning finishes. Track discovery,
installation, and OS readiness as separate lifecycle stages. Installed-OS
readiness requires administration through the intended routed path and an
operational host network function. NFS availability is a lab test, not an image
boot dependency.

Acceptance requires both hosts to mount the same export, exchange checksummed
files, and lose storage reachability when VPC membership is withdrawn.
