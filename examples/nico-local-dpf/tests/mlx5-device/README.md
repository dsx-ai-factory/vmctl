<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# mlx5 DPF adapter test

Run on an ARM64 KVM host with the installed `vm` matching its user daemon,
`library/ubuntu-26.04-arm64:latest`, a compiled `mlx5-dpf`, the official MFT
4.34.1-25 ARM64 package, cached Ubuntu ARM64 OVS dependencies, and a directory
containing ARM64 builds of `flint`, `mlxconfig`, `mlxprivhost`, and `mlxfwreset`
from this example:

```sh
command -v vm
systemctl --user show vm-daemon.service -p MainPID -p ExecStart
bash examples/nico-local-dpf/tests/mlx5-device/run.sh \
  /absolute/path/to/mlx5-dpf \
  /absolute/path/to/mft_4.34.1-25_arm64.deb \
  /absolute/path/to/ovs-debs \
  /absolute/path/to/adapters
```

The test owns `nico-mlx5-test-host`, `nico-mlx5-test-dpu`, and their logical
device, and removes them on success or failure. It creates one host client,
one DPU client, and one DPU server. Repeated driver unbind/rebind checks command
queue creation and resource teardown. The DPU adapters forward restricted mode
and a mixed DPF profile to official MFT; direct vendor queries verify the device
owns the results. The test also checks the retained inventory shim, the NPD
alias, default reset, rejection of unsupported board settings, and pending/active
reset status across a host restart. PF, VF0 and VF15 use real `mlx5_core`
interfaces and the example's systemd backend. Independent intercept
bridges carry the same IP subnet in isolated namespaces. Hash-checked TCP,
removal of only VF15's forwarding path, and OVS restart test delivery,
isolation, and reconstruction from device state.

This tests device/OS integration. It does not run NICo/DPF controllers, BFB
provisioning, HBN service chains, or the upstream two-PF performance suite.
