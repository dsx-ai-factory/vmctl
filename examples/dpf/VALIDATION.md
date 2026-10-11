<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Validation

The following checks were validated on 2026-10-10 using the installed vmctl
daemon/client, native ARM64 KVM, and the Ubuntu 26.04 ARM64 parent image:

- `vm stack ... validate` accepts the complete twelve-VM topology.
- All example shell entrypoints pass `bash -n`.
- The probe image builds through `vm build`; a fresh VM passes SSH readiness,
  role identity, iperf3/tcpdump/Python checks, and reports `aarch64`.
- The management image builds through `vm build`; a fresh VM passes SSH
  readiness, role identity, kubeadm/kubectl/Helm checks and active containerd,
  and reports `aarch64`.

Image outputs:

| Role | Image digest |
|---|---|
| probe | `sha256:e65da474647244e9b83f7bcc76327f2fdd188c97194766843f9ad18def28f425` |
| management | `sha256:db637a2cdf0a8a7629937ae824a6567ba31f8c71c13e493fae02cdb32e208697` |

Not yet validated: a complete from-source build of every role, fresh twelve-VM
bootstrap, DPU provisioning, and upstream e2e coverage for this new stack.
These image smoke checks do not establish those results. See the separate
[upstream coverage report](test-configs/RESULTS.md) for device-backed test
coverage and its environment requirements.
