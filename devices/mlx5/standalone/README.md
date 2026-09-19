<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Standalone host and DPU acceptance

All mlx5 guest acceptance belongs in this stack, independently of the DPF
framework example. It has one host VM, one DPU VM, and one logical device:

| Guest | Attachment | PCI function | Control BAR |
|---|---|---|---|
| `mlx5-host` | `host` | `15b3:a2d6` | BAR1 |
| `mlx5-dpu` | `dpu` | `15b3:a2d6` | BAR1 |
| `mlx5-dpu` | `server` | `1234:11f2` | BAR0 |

Both clients access the same persistent mode authority. The DPU runs
`mlx5-backend@nic.service`, with its database on the DPU disk. Attachment
identities and connections are managed by vmctl. The server authenticates each
client's role through that membership; guest request bytes cannot choose it.

The supplied [vm.yaml](vm.yaml) uses Arm KVM and the Ubuntu 26.04 Arm library
image, as used on Spark. The host needs the native vmctl QEMU frontend and a
matching vm daemon/client with stack 0.5 triple-attachment support. For x86_64,
use an x86_64 image and architecture, and its corresponding firmware; the same
device and test workflow supports q35. Guest binaries must match guest Linux
architecture and include cgo MMIO support.

Build the checkout with `just build` and make its `mlx5-control` and
`mlx5-backend` guest binaries available. With the matching test `vm` in PATH:

```sh
./devices/mlx5/standalone/test.sh /path/to/mlx5-control /path/to/mlx5-backend
```

Run this in a disposable test catalog: the workflow owns the
`mlx5-standalone` stack and tears it down on success or failure. It provisions
the guest binaries and systemd unit, enables the server PCI function at every
service start, and explicitly initializes mode to `zero-trust`. It checks:

- One client in the host and separate client/server PCI functions in the DPU.
- Shared queries, DPU mode changes, host denial in zero-trust mode, host writes
  in trusted-host mode, and rejection of a stale generation.
- Persistent mode across backend restart and complete host/DPU VM stop/start.
- Timeout while the backend is stopped, followed by query recovery without
  accepting a late response for a new request.
- DPU administration while the host VM is off, and automatic backend startup
  after the DPU VM restarts.

Packet acceptance then verifies the PF and two VFs with stock `mlx5_core`:

- Bidirectional ping and 1 MiB TCP echo integrity, with connections initiated
  from each side and packet counters observed at the DPU TAPs.
- Bridge removal stops traffic and bridge restoration recovers it.
- Two real VF PCI functions, stock driver binding, and `virtfn`/`physfn` links.
- Separate namespaces and DPU bridges deliberately reuse the same IP addresses.
  Removing VF1 forwarding must leave the PF and VF2 operational.
- Disabling and recreating VFs clears their hardware state and restores traffic,
  while the PF remains usable.
- Driver receive queues start without timeout recovery.

The packet service creates `mlx5h0`, `mlx5h1`, `mlx5h2`, and `mlx5d0`. Linux
network configuration belongs to the DPU OS. The workflow uses Linux bridges;
OVS and hardware representor behavior are not exercised here.

Success prints `MLX5_TRIPLE_ATTACHMENT_PASSED`,
`MLX5_PF_DPU_FORWARDING_PASSED`, `MLX5_DRIVER_QUEUE_HEALTH_PASSED`, and
`MLX5_VF_DPU_FORWARDING_PASSED` before teardown. Teardown deletes the DPU disk and
its firmware state; stop/start retains it. Unit and native ABI
tests additionally cover malformed requests, source spoofing, queue pressure,
storage failures, and independent function reset.

PF and two-VF forwarding, isolation, and VF recreation have passed on Spark;
see the device [verification record](../README.md).
