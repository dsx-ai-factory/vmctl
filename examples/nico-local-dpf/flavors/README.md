<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Native DOCA flavor

[doca-on-v1.yaml](doca-on-v1.yaml) is the only supported flavor. Image construction
installs its spec into NICo's controller-owned BF3 flavor before hardware is
enrolled. NICo and DPF retain ownership of provisioning; do not apply this
reference manifest over an enrolled cluster.

The DPU image provides vendor DOCA OVS, native socket binding, switchdev setup,
and the OVS startup gate. The flavor supplies NVConfig, hugepage reservation,
HBN configuration, and invokes the native initializer. There is no software
OVS fallback, request translator, or host/VF-link shim.

Native port initialization and HBN forwarding have worked on Spark. Full
unassisted provisioning, reboot persistence, and performance acceptance must
be rerun with each changed image; see [acceptance](../native-doca-acceptance.md).
