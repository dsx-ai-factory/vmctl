<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Software mlx5 NIC and DPU backend

This device implements a stock-driver NIC with host PF/VF allocation and
DPU forwarding. The host PF sends and receives Ethernet frames
through a DPU Linux bridge with an unchanged `mlx5_core`/`mlx5e` driver. Two real
SR-IOV VFs also pass bidirectional traffic, forwarding isolation, and
disable/recreation checks.

The production entrypoint, `cmd/mlx5-device`, declares one logical device with
three attachments: a host client, a DPU client, and a DPU server. Run guest tests
in the [standalone stack](standalone/README.md), independently of DPF. The
[control protocol](CONTROL.md) keeps privilege mode in a device-owned snapshot through `VMD.FS()`,
outside VM disks, and authenticates attachment roles through vmctl membership.

## Device and packet path

Clients expose `15b3:a2d6`, Ethernet class, a 1 MiB firmware BAR0, a 4 KiB control
BAR1, and 32 MSI-X vectors in frontend-managed BAR5. The host declares two
`15b3:101e` VFs. Each VF has independent command, memory-key, queue, interrupt,
and DMA state. VF BAR1 has no PF management interface. Both client PFs also
expose a 24-byte PCI vendor capability for MFT. The DPU server is a separate
`1234:11f2` function with a read-only configuration BAR0, packet BAR1,
and a reserved BAR2. The server model owns control and management requests.

The model implements:

- Command revision 5, 32 descriptor slots, checksummed bounded DMA mailboxes,
  and polling/event completions with payload-before-ownership ordering.
- HCA initialization, capability negotiation, port administration and link
  events, PD/UAR/transport-domain allocation, and physical memory keys.
- MSI-X event queues; cyclic send/receive queues; 64/128-byte completion
  entries; TIS/TIR/RQT resources; and bounded receive flow-table steering.
- Internal NOP completions while the link is down, allowing the stock driver's
  receive queues to start before it raises the port.
- Scatter/gather Ethernet DMA, checksums, bounded TCP segmentation, receive
  VLAN stripping, resource ownership checks, and transport backpressure.
- Declared SR-IOV capacity, PF-controlled VF enable/disable, separate PCI
  functions, and per-function packet demultiplexing.

The authenticated packet transport carries Ethernet frames tagged by function.
The DPU service maps them to `mlx5h0` (host PF), `mlx5h1`/`mlx5h2` (host VFs),
and `mlx5d0` (DPU client PF). These TAPs are nonpersistent and owned by the
backend process. The DPU service restores their Linux bridge or OVS
membership from effective device state; addresses and uplink policy belong to the OS. The service consumes packets arriving while a TAP is down as
ordinary packet loss; errors on an active TAP remain terminal.

`mlx5-backend agent --bar RESOURCE0 --packet-bar RESOURCE1 --networking linux`
queries firmware at startup and on generation changes. The systemd service has
no database. Restarting it recreates the effective TAPs and their bridge
membership. Use `--networking ovs` for OVS, or `none` for externally managed
network membership. `mlx5-backend query --bar RESOURCE0` displays the same
snapshot while the agent runs.

Firmware uses the logical device's `VMD.FS()` namespace. Core tests
verify retention after removing a VM attachment; the public stack CLI still
needs a DPU-only replacement operation. Removing the logical device with stack
teardown deletes its state. New devices initialize once in zero-trust mode. Missing previously
initialized or corrupt state fails closed. Official management tools continue
working while the DPU OS service is stopped, provided the server attachment runs.

Unimplemented commands and offloads fail explicitly. This model does not yet
provide RDMA, RShim, hardware representor semantics, or complete hardware
statistics. The [official MFT workflow](standalone/MFT.md) installs unchanged
vendor binaries in both guests. The device implements their PCI VSC/ICMD path
and the register/NVConfig subset for `mlxprivhost` mode and `mlxconfig`
`INTERNAL_CPU_MODEL`, `NUM_OF_VFS`, and `SRIOV_EN`. Privilege uses the same
authority as the custom control protocol. Individual BlueField restriction
flags are rejected until their enforcement exists. Saved `NUM_OF_VFS` and
`SRIOV_EN` take effect on host VM restart. The maximum is 16 VFs, with capacity
for two in the factory configuration. Effective PCI capacity and DPU TAPs
follow those settings. Firmware identity remains `VMCTL_SOFTWARE`.

## Verification

The [Spark run with main's installed runtime](standalone/MFT.md#spark-main-runtime-and-16-vf-verification-2026-09-20)
passed the complete official MFT workflow, including 16-VF enumeration,
VF0/VF15 traffic and isolation, restoration to two VFs, and PF/VF Linux
bridge and OVS recovery. The DPF example conversion is separate work.

The current revision uses the merged DMA, setup, filesystem, MSI-X, PCI vendor
capability, and SR-IOV APIs. A fresh [standalone amd64 run](standalone/MFT.md#merged-framework-and-filesystem-verification-2026-09-20)
passed official MFT state checks, PF/VF forwarding, isolation, VF recreation,
and Linux bridge/OVS recovery after the `VMD.FS()` rebase. Native device race and
ABI tests also passed on amd64 and Spark ARM64.

The earlier prototype, after its ABI 2 rebase, the [amd64 standalone workflow](standalone/MFT.md#abi-2-rebase-verification-2026-09-20)
also passed official MFT state checks, PF/VF forwarding and isolation, VF
recreation, and Linux bridge/OVS recovery in a disposable nested-KVM VM.

The byte layout reference is upstream Linux v6.12. Live acceptance uses Ubuntu
26.04 Arm, kernel `7.0.0-30-generic`, KVM with host CPU passthrough, and the
checkout's QEMU 9.2.4 frontend on Spark. Tests used an isolated daemon on Spark;
the installed daemon was not replaced.

The [device-owned firmware verification](standalone/MFT.md#device-owned-firmware-verification-2026-09-19)
adds official-tool reset activation, boot-time network reconciliation, and a
separate OVS forwarding/service-recovery run. DPU OS replacement remains blocked
by the stack CLI's ownership guard.

The initial packet implementation was verified on 2026-09-19 from a fresh
stack with exit status 0:

- Both clients bound the stock `mlx5_core` driver and created netdevs. The host
  enabled two `15b3:101e` VFs at `0000:01:00.1` and `0000:01:00.2`, with real
  `virtfn`/`physfn` links and the same stock driver.
- PF and both VFs passed bidirectional ping and TCP connections initiated from
  each side. Every TCP check echoed 1,048,576 bytes in each direction with
  SHA-256 `fbbab289f7f94b25736c58be46a994c441fd02552cc6022352e3d86d2fab7c83`.
- Removing the PF TAP from its DPU bridge stopped traffic; restoring it
  recovered traffic. Removing VF1's bridge membership stopped only VF1 while
  PF and VF2 kept working. All three isolated paths deliberately reused the
  same IP addresses.
- Both VFs passed the same traffic checks after disabling and recreating them.
  PF ping remained successful with VFs active, after removal, and after
  recreation. Ten TCP integrity checks passed in total.
- Driver receive queues started without timeout recovery. Internal NOP
  completions now work while the link is down; a regression test reproduces
  the previous failure and the live workflow checks the kernel log.
- Shared mode changes, denied host writes in zero-trust mode, stale-generation
  rejection, service absence/recovery, and persistence across backend restart
  and host/DPU VM stop/start all passed before packet acceptance.

Final DPU TAP counters confirmed traffic on each function:

| Function | TAP | RX packets | TX packets |
|---|---|---:|---:|
| Host PF | `mlx5h0` | 2,274 | 2,377 |
| Host VF1 | `mlx5h1` | 4,585 | 4,667 |
| Host VF2 | `mlx5h2` | 4,492 | 4,714 |

The recorded `mlx5_core.ko.zst` SHA-256 was
`01edcf628e4a8ed69b379dd18f8f04cc2ffc90528a988e8f9637da22e610d8b3`;
module vermagic was `7.0.0-30-generic SMP preempt mod_unload modversions aarch64`.
The workflow printed all four acceptance markers and removed both VMs.
Follow-up VM, stack, and logical-device inventories were empty.

The [initial official MFT acceptance](standalone/MFT.md#initial-mft-verification-2026-09-19) also
passed with unchanged NVIDIA MFT `4.34.1-25`: shared privilege changes,
device-side host denial, NVConfig persistence through backend and VM restarts,
and the same PF/two-VF forwarding, isolation, and recreation tests. The custom
control interface and official tools observed the same mode and generation.

Host-safe tests exercise native C ABI loading, DMA errors, malformed command
buffers, resource ownership, queue wrap/arming, packet integrity, bounded
backpressure, function isolation and cleanup. A 20-second firmware-dispatch fuzz
run completed over 250,000 executions. Use the repository build and checks:

```sh
just build
go test ./devices/mlx5/... ./pkg/device/native ./internal/devicecore ./internal/clients/qemu
go test -race ./devices/mlx5/... ./pkg/device/native
```

For that initial implementation, the full Go suites in ordinary and recovery-instrumented builds, builder tests,
targeted race tests, repository-wide vet (including recovery instrumentation),
Staticcheck, Gosec, formatting, license checks, and native QEMU builds passed.
Dynamic creation/removal of PFs and broader vendor management tooling remain
future work.

## Source references

- [Initialization segment and completion layouts](https://github.com/torvalds/linux/blob/v6.12/include/linux/mlx5/device.h).
- [Firmware command field definitions](https://github.com/torvalds/linux/blob/v6.12/include/linux/mlx5/mlx5_ifc.h).
- [Command submission](https://github.com/torvalds/linux/blob/v6.12/drivers/net/ethernet/mellanox/mlx5/core/cmd.c).
- [Ethernet transmission](https://github.com/torvalds/linux/blob/v6.12/drivers/net/ethernet/mellanox/mlx5/core/en_tx.c).
- [Ethernet reception](https://github.com/torvalds/linux/blob/v6.12/drivers/net/ethernet/mellanox/mlx5/core/en_rx.c).
- [Driver SR-IOV lifecycle](https://github.com/torvalds/linux/blob/v6.12/drivers/net/ethernet/mellanox/mlx5/core/sriov.c).
- [QEMU SR-IOV frontend](https://github.com/qemu/qemu/blob/v9.2.4/hw/pci/pcie_sriov.c).
