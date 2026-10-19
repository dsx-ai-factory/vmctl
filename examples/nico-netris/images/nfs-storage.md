<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NFS storage image

Provide one ordinary Linux VM exporting persistent storage to the compute VPC
through a single data port on ToR-2. It has no DPU, NICo agent, EVPN daemon, or
local VXLAN endpoint; Netris configures its switch-side tenant attachment.

## Contents and resources

Derive from `library/ubuntu-26.04-amd64:latest` or the ARM64 equivalent, matching
the deployment host. Pin the resolved parent identity in build provenance.
Install `nfs-kernel-server`, `nfs-common`, and basic network diagnostics.
Initial lab sizing: 2 vCPUs, 4 GiB RAM, 16 GiB root disk, and a separate 32 GiB
stack-owned persistent data volume using the existing volume contract.

Serve NFSv4 over TCP 2049. Disable legacy NFS versions for this example. Export
`/srv/nfs/vpc` with root squashing and explicit authorized compute client CIDRs.
Use consistent test UID/GID ownership on clients and server. These are lab
AUTH_SYS permissions, not cryptographic tenant authentication.

## Deployment configuration

Runtime inputs are storage tenant IP/prefix, gateway, authorized client CIDRs,
and the stable data-volume identity. A management NIC is optional for lab
administration; disable IP forwarding and bind/restrict NFS to the tenant path.
Do not enable an unrestricted wildcard export or management-plane NFS access.

Mount the data volume before enabling exports. Initialize only an explicitly
identified empty volume; preserve an existing filesystem and fail on unexpected
contents or identity. Never fall back to exporting the root disk's empty mount
directory when the data volume is absent. Store sample data at runtime.

## Readiness and acceptance

Image readiness checks installed capability over SSH; the unconfigured image
keeps NFS masked. Deployment readiness must require the expected data mount,
running NFS service, and the exact intended export, and must fail when the
persistent volume is unavailable.
Acceptance mounts from both compute hosts, writes and verifies checksummed
files, and verifies persistence after VM restart. Check that NFS is unreachable
from management and from a different VPC. Test switch-side membership withdrawal
independently of export restrictions so the test proves network isolation.
