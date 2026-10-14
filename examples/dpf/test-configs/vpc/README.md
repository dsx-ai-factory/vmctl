<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# VPC functional profile

Run the upstream `DPFVPCOVN && !Provisioning && !SNAP` group sequentially after
other suites finish cleanup. Exclude `verify performance with iperf` for the
mock-device functional profile; those assertions target hardware throughput.
Keep isolation, addressing, metrics, and same-node/cross-node ping assertions.

Configure each shared mlx5 device with 16 VFs to match the DPU flavor:

```yaml
parameters:
  num_vfs: '16'
  sriov_enabled: 'true'
  privilege_mode: zero-trust
```

Preserve each device's existing `mac` parameter. Apply with `vm stack up`;
the coordinated attachment restart makes the settings effective on both sides.
The DPU flavor's `NUM_OF_VFS=16` must agree with these host-owned parameters.
Before testing, verify host PCI `sriov_totalvfs` is 16, enable the required
VFs through the host configuration, and confirm the DPU exposes VF2/VF3
representors. A saved firmware query alone does not verify PCI capacity.

The upstream OVN chart reserves NodePorts 30641 (northbound) and 30642
(southbound). Keep these ports available and check for conflicting Services
before starting, including after provisioning-controller restarts. If the BFB
registry occupies either port, move its incidental NodePort to an unused port
while preserving the configured BFB download endpoint, then verify downloads.
