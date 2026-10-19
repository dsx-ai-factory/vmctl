<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo DPF controller image

Reuse the existing NICo DPF control-plane chain and its library-owned lab layer
for discovery, provisioning, allocation, and DPU service scheduling. Pin source
through [source.env](../../../library/nico/source.env) and record the resolved
commit. Build a new child with the selected OS payloads; topology is runtime configuration.

## Contents and resources

Use [the lab recipe](../../../library/nico/lab-arm64/build/Image.pkr.hcl) with the
`library/nico-dpf-arm64:latest` parent. Retain real
NICo/DPF services, their backing services, registry, boot artifacts, BMC support,
and the unmodified HBN/CNI payloads used by the existing DPF example.

Plan native ARM64 deployment, 32 vCPUs, 48 GiB RAM, and a 220 GiB disk. CPU/RAM
follow the current checked-in DPF stack; disk follows the lab recipe. Reduced
sizing requires measured qualification. This controller is one runtime VM.

## Build and runtime boundary

The deployment stack supplies the two-system inventory, service networks, and
topology at runtime. Stage source, host OS, DPU install payloads, the native
specification, and stock CNI artifacts before image cache lookup. Compile helpers
inside the image using the existing source-staging flow. Keep runtime certificate renewal,
controller identity initialization, and enrollment in the established lifecycle.

Attach admin, OOB, and fabric/service networks. Provisioning must use the routed
SONiC path with correct return routes. Replace FRR-specific orchestration calls
with the selected Netris integration; do not silently retain a third FRR ToR.
NICo remains authoritative for allocation and DPU intent in the proposed split.

## Readiness and acceptance

Require native controller APIs and backing services to be ready. Separately
verify DPF catalog readiness, boot artifact availability, and service routes
before discovery. Acceptance provisions both host/DPU pairs, allocates them to
one VPC, and recovers their state after controller restart.

Resolve service-route exchange, provisioning egress, and the NICo-to-Netris
tenant mapping before claiming this controller child is deployable.
