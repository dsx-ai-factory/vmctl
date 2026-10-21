<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Host

A host is the Linux environment that supplies CPU, memory, storage, networking,
and virtualization support for VMs. It can be a physical machine or a suitably
configured VM.

## Running workloads

The host runs the user's [daemon and runtime](runtime.md). Host preparation
provides the dependencies and permissions needed to run workloads.

Matching guest and host CPU architectures allows hardware acceleration through
KVM when available. Cross-architecture execution uses slower software emulation.

## Placement across hosts

Each host manages its own resources. For a multi-host lab, you choose where
workloads run, make images available there, and connect the required networks.
vmctl does not schedule VMs across hosts or synchronize their stack files.

See [installation](../installation.md) for preparation and
[compatibility and support](../../compatibility.md) for host requirements.
