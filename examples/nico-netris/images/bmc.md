<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# BMC image

Reuse the [DPF BMC recipe](../../nico-local/bmc/build/Image.pkr.hcl) for four
instances: one host BMC and one DPU BMC for each compute system. The same
architecture-matched image can serve both roles through deployment configuration.

## Contents and resources

Retain the existing library BMC parent, pinned public `bmc-mock` source and
approved patches, Redfish services, and bounded power/media adapters.
Allocate 1 vCPU, 1 GiB RAM, and an 8 GiB disk per BMC. Choose the architecture
matching its native VM host; ARM64 is the initial compute-side placement.

## Identity and lifecycle

Attach only the existing required management/bootstrap networks. Configure a
unique Redfish identity and exactly one stack-declared power target per instance.
The host and DPU targets must never be interchangeable. Preserve the daemon's
vsock-based target authorization; no BMC receives arbitrary machine-control
authority. Supply credentials using the existing lab enrollment workflow.

Keep hardware firmware metadata consistent with the DPU image and existing
NICo discovery contract. Do not synthesize successful power, firmware, or
installation state when the corresponding operation fails.

## Readiness and acceptance

Require a responsive authenticated Redfish service with the correct target
identity. Verify host network-first boot, DPU virtual-media installation, and
power transitions against the intended machine. Check that another system's
power target cannot be controlled. BMC readiness alone does not imply that
host discovery or DPU installation has completed.

## Cached application and OOB attachment

Build the reusable BMC parent, then [the cached child](../bmc-cached/README.md).
Deploy `nico-netris/bmc-cached`: the ARM64 mock container is loaded into Podman
at image-build time. Runtime pulls are disabled; missing application content
fails with a rebuild instruction. Role, identity, firmware metadata, account
state, and power-target authorization remain per-instance runtime concerns.

All four BMC interfaces attach to the shared `oob` bridge alongside NICo,
Netris, and both ToR management ports. The third OOB switch is tabled.
Netris uses `192.168.50.2`, within NICo's `reserve_first = 5` exclusion, so
it cannot collide with dynamically allocated DPU or BMC addresses.
