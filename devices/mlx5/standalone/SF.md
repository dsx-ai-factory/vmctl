<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Native Ethernet SFs with software OVS

The DPU client exposes 63 native mlx5 subfunctions. The stock kernel driver
creates their auxiliary devices, Ethernet interfaces and representors through
ordinary `devlink` commands. OVS connects the representors using its Linux
software datapath. These SFs do not use veth pairs, fabricated sysfs entries,
CLI replacements, RDMA, or TC hardware offload.

Each SF owns a command queue and firmware resources in a 1 MiB BAR2 window.
The 64 MiB PCI aperture contains 63 usable windows; the last window is inactive.
The firmware reports the exact count through `max_num_sf`, which Linux exposes
as the `max_local_SFs` devlink resource. Receive steering budgets cover every
SF plus the host and uplink representors, using the advertised MSI-X vector
count as the upper bound on possible channels. Logarithmic resource limits
round those budgets up to powers of two.
Completion, send and receive queue budgets also include each representor's
drop queue and the native driver's internal-control queues, so bringing the
entire pool up cannot exhaust a smaller fixed queue limit.
Each SF shares the parent PCI DMA domain and MSI-X vectors.
The device implements allocation, activation, state-change events, MAC/node-GUID
configuration, receive steering and representor packet delivery. The original
host/client/server triple attachment remains unchanged; no core device API or
stack schema change is needed.

The SF number is a software identifier; 63 is the simultaneous allocation
limit, not the largest SF number. SF allocation and queue state are volatile
HCA resources. DPU OS configuration recreates them after reset. Persistent
firmware mode and identity continue to belong to the logical device's filesystem.

Default SF MAC addresses are consecutive: the parent PF MAC plus `0x8000`
plus the SF allocation-slot index. Addition wraps within the lower 40 bits;
the first byte is retained with the locally administered unicast bits set.
This reserves a range separate from the host PF/VF low-byte addresses and
prevents SF services from sharing the old fallback MAC. Reallocating the same
slot derives the same default, while a MAC explicitly programmed through devlink
survives an SF reset. The software SF number does not determine this default.

## Acceptance workflow

Use the same disposable catalog and matching installed `vm` described in the
[standalone instructions](README.md). Run:

```sh
./devices/mlx5/standalone/sf-test.sh
```

`MLX5_STACK` selects the existing Arm or amd64 stack. `MLX5_OVS_DEB_DIR` can
supply cached Ubuntu packages when the guests lack package-server access.
The workflow owns and removes both VMs and the logical device, including after
failure. It installs OVS in the DPU guest and tests:

- Discovering capacity through `devlink resource show`, allocating all reported SFs through the real driver and rejecting an additional SF.
- Activating all reported native SF Ethernet drivers simultaneously.
- Native auxiliary device registration and MAC configuration through devlink.
- Two native SF netdevs in separate namespaces, connected only through their
  representors in software OVS.
- Bidirectional ping, unfragmented 9216-byte IP packets and 1 MiB TCP echo integrity with connections initiated
  from each side.
- Representor removal stopping traffic, and restoration recovering it.
- SF deletion/recreation followed by the same packet tests, then return to
  legacy mode with no SF auxiliary devices left behind.

The success markers are `MLX5_NATIVE_SF_CAPACITY_PASSED` and
`MLX5_NATIVE_SF_OVS_FORWARDING_RECREATION_PASSED`.

The test DPU is Ethernet-only. It blacklists and unloads `mlx5_ib`, keeping
`mlx5_core` loaded. On the tested kernel, `enable_rdma=false` alone does not
prevent the separate RDMA representor driver from probing. That driver requires
RDMA operations this device does not implement. This configuration belongs in
the dedicated DPU guest, not on a development host with unrelated RDMA devices.
Firmware vport and PPCNT queries expose software packet statistics; physical
wire behavior is not modeled. The acceptance uses actual traffic and TCP payload
integrity rather than treating counters as proof of delivery.

## Command sequence

For a DPU PF at `0000:01:00.0`, after selecting the Ethernet-only guest profile:

```sh
devlink dev eswitch set pci/0000:01:00.0 mode switchdev
devlink port add pci/0000:01:00.0 flavour pcisf pfnum 0 sfnum 1
devlink port show
```

Use the returned port handle to set `hw_addr` and `state active`. Wait for its
native `mlx5_core.sf.N` auxiliary device and devlink registration. Set
`enable_eth=true` with `cmode driverinit`, then reload that auxiliary devlink
device. The kernel creates the SF Ethernet interface beneath the auxiliary
device's `net/` directory. The parent port's `netdev` is its representor; that
is the interface to attach to OVS. The acceptance script discovers these
identifiers rather than assuming the auxiliary index equals the SF number.

For removal, set the port function `state inactive`, wait for the auxiliary
device to disappear, and delete the devlink port. Normal OVS and namespace
configuration is owned by the DPU OS.

## Main-based merge verification, 2026-09-23

A fresh Spark stack passed both success markers with the device rebased on
main's merged event API. The test discovered and activated all 63 native SF
Ethernet drivers using stock kernel 7.0.0-30-generic and OVS 3.7.1. Both
forwarding cycles passed bidirectional ping, MTU 9216, four 1 MiB TCP integrity
checks, OVS isolation/recovery, and SF removal/recreation. The workflow exited
zero and removed its two VMs and logical device. The retained DPF stack was
not modified.

## Spark verification, 2026-09-20

The standalone Spark run passed both markers with Ubuntu 26.04 Arm,
`7.0.0-30-generic`, OVS 3.7.1, and main's installed vm runtime at `063ca7ac`.
All 32 native SF Ethernet drivers attached simultaneously. Two SFs then passed
both forwarding cycles, including OVS isolation and recovery. Four TCP checks each verified
1,048,576 bytes in each direction, with SHA-256:

```text
fbbab289f7f94b25736c58be46a994c441fd02552cc6022352e3d86d2fab7c83
```

The unchanged `mlx5_core.ko.zst` module had SHA-256
`01edcf628e4a8ed69b379dd18f8f04cc2ffc90528a988e8f9637da22e610d8b3`.
All SF auxiliary devices were removed and the PF returned to legacy mode.
The acceptance workflow exited successfully and removed both VMs and the
logical device; the 13 existing lab VMs remained unchanged.
The existing PF/VF acceptance also passed shared-state persistence, guest
restarts, ping/TCP forwarding, VF isolation and recreation, and OVS service
restart recovery. Its workflow exited successfully and removed its stack.
The separate DPF conversion uses native SFs and Ethernet resource selectors.
That conversion and full DPF packet acceptance remain follow-up work.

On 2026-09-21, the same Spark stack also passed at MTU 9216: all 32 SFs
attached, both forwarding cycles passed unfragmented 9216-byte IP packets
and bidirectional 1 MiB TCP integrity checks, and representor removal and
restoration enforced isolation. The workflow removed both VMs and the device;
the 13 existing lab VM processes were unchanged. This run covers the RX
scatter-buffer flag fix; full DPF acceptance remains pending.

The PF/VF regression also passed on 2026-09-21 with the same device source.
It covered device state across VM restarts, PF jumbo ping and TCP through
the inter-attachment transport, VF isolation/recreation, and PF/VF forwarding
after the OVS backend restarted. Its stack was removed successfully.

The 63-SF profile passed the standalone workflow on 2026-09-21 with an
eight-CPU DPU. The test discovered the capacity through devlink, attached all
63 native Ethernet drivers, and rejected the next allocation. Both forwarding
cycles passed jumbo ping, bidirectional TCP integrity, OVS isolation/recovery,
and SF recreation. The stack was removed and the 13 existing lab VM processes
were unchanged. This verifies the device capacity; full DPF service rollout
and tenant forwarding still require the separate DPF acceptance.

The example's boot-pool regression also passed on an eight-CPU, 8 GiB DPU.
With the parent port using its eight advertised channels and one queue per SF,
all 63 SF endpoints and representors reached MTU 9216/up in 263 seconds,
within the unchanged five-minute service deadline. About 5.3 GiB remained
available and repeat reconciliation passed. This test covers the OS queue
policy, udev rename settlement and derived parent queue budgets. It cleaned
its stack and left the 13 existing lab VMs unchanged.

The wire protocol and driver lifecycle follow the upstream
[SF driver](https://github.com/torvalds/linux/tree/v6.17/drivers/net/ethernet/mellanox/mlx5/core/sf)
and [representor driver](https://github.com/torvalds/linux/blob/v6.17/drivers/net/ethernet/mellanox/mlx5/core/en_rep.c).
