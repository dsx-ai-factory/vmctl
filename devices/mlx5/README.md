<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Software mlx5 NIC and DPU backend

This device implements a stock-driver NIC with host PF/VF allocation and
DPU forwarding. The DPU's embedded switch manager exposes native host PF/VF
representors to the unchanged `mlx5_core`/`mlx5e` driver. Software OVS
selects how those representors forward traffic. Direct native Linux-bridge
attachment requires metadata offload that is not implemented.
The DPU also supports [native Ethernet SFs and software OVS](standalone/SF.md)
through the stock driver's auxiliary devices and representors.

The production entrypoint, `cmd/mlx5-device`, declares one logical device with
three attachments: a host client, a DPU client, and a DPU server. Run guest tests
in the [standalone stack](standalone/README.md), independently of DPF. The
[control protocol](CONTROL.md) keeps privilege mode in a device-owned snapshot through `VMD.FS()`,
outside VM disks, and authenticates attachment roles through vmctl membership.

## Device and packet path

Clients expose `15b3:a2d6`, Ethernet class, a 1 MiB firmware BAR0, a 4 KiB control
BAR1, and 32 MSI-X vectors in frontend-managed BAR5. The host reserves up to 16
`15b3:101e` VFs, with two enabled in the factory configuration. Each VF has independent command, memory-key, queue, interrupt,
and DMA state. VF BAR1 has no PF management interface. The DPU client adds a
64 MiB BAR2 containing 63 independent SF windows. Both client PFs
expose a 24-byte PCI vendor capability for MFT. The DPU server is a separate
`1234:11f2` function with a read-only configuration BAR0, a 32 KiB packet BAR1,
and a reserved BAR2. The server model owns control and management requests.

The model implements:

- Command revision 5, 32 descriptor slots, checksummed bounded DMA mailboxes,
  and polling/event completions with payload-before-ownership ordering.
- HCA initialization, capability negotiation, port administration and link
  events, PD/UAR/transport-domain allocation, and physical memory keys.
- A DPU-client switch-manager identity derived from the persisted device ID,
  allowing the native driver to expose `phys_switch_id`. Bounded e-switch
  steering connects native SFs and remote host PF/VFs to their representors. The DPU reserves all 16 host VF slots, so
  activating a larger host VF limit requires only the host restart. TC, tunnel and
  RDMA acceleration are not advertised; host PFs and VFs do not advertise switch
  management.
- MSI-X event queues; cyclic send/receive queues; 64/128-byte completion
  entries; TIS/TIR/RQT resources; and bounded receive flow-table steering.
- Internal NOP completions while the link is down, allowing the stock driver's
  receive queues to start before it raises the port.
- Scatter/gather Ethernet DMA, checksums, bounded TCP segmentation, receive
  VLAN stripping, MTUs up to 9216, resource ownership checks, and transport
  backpressure. Interfaces retain a default MTU of 1500.
- Declared SR-IOV capacity, PF-controlled VF enable/disable, separate PCI
  functions, and per-function packet demultiplexing.
- Q counter allocation, deallocation, and always-zero query, with an
  advertised `max_qp_cnt`. This lets the stock driver's IB representor load
  succeed on kernel 7.0, where `mlx5_ib` is not blacklisted; the stock driver
  otherwise fails `ALLOC_Q_COUNTER`, which fails the representor probe and can
  reach a driver unwind bug when tearing an eswitch representor back down.
- ACCESS_REG PPCNT (always-present IEEE 802.3/RFC 2863/RFC 2819 groups,
  always-zero counters) and NODE_DESC, both queried unconditionally by the
  stock driver during representor and RDMA device bring-up on kernel 7.0.
- Embedded-CPU identity, `QUERY_ESW_FUNCTIONS`, remote host capability/vport
  queries, and native e-switch function-change events. PCI attachment publishes
  the complete enabled VF set; disconnect and last-VF removal withdraw it.
  Reconnect exchanges a fresh snapshot through peer notifications.

### Representor miss meters

The switch manager implements flow-meter ASO objects (`0x24`), unconditional
byte-mask ACCESS_ASO writes, one execute-ASO action per FDB entry, metadata
register color matching, and one flow counter per entry. Counter allocation
supports single counters and aligned groups of 128, with 256 counters per
function and bulk reads of up to 128 slots. Unallocated slots in a bulk read
return zero; referenced allocations cannot be freed. Objects contain two
independent single-bucket meters; allocation ranges are bounded to 64 objects
and the function to 256 objects. Meter programming completes without carrier.
Packet-mode meters charge 128 internal bytes per packet. Transport retries do not consume credit
or increment counters until the packet is accepted or dropped. Referenced
meters, counters, and protection domains cannot be freed.

This supports the vendor representor `rep_config/miss_rl_cfg` command path.
The stock Ubuntu driver does not supply that interface. The
[library DPU image](../../library/dpu/build/install-mlx5-driver.sh) installs unmodified,
SHA256-pinned DOCA 3.2.3 runtime packages with Ubuntu 24.04's 6.8 generic kernel
and matching headers. Vendor kernel source stays in the guest runtime package;
it is not copied into this source tree. Other ASO object types, conditional or
readback WQEs, byte-mode or dual-bucket meters, and NIC-RX execute-ASO are unsupported and
return errors.

Model regression tests cover allocation, programming, packet coloring, burst
exhaustion/refill, drop counters, lifetime checks, and transport backpressure.
Station ARM64 nested-KVM acceptance with the vendor driver on kernel 6.8.0-142
passed installation, nonzero sysfs configuration, disable/re-enable, counter
clear, and guest restart. At 1 packet/s with a burst of 2, a 200-frame burst
delivered 2 frames and counted 198 drops; disabling the meter delivered all 200.
Two bursts separated by 2.2 seconds delivered 4 frames and counted 396 drops.
The test interfaces disable DHCP and IPv6 to isolate the measured traffic.
These checks validate representor miss metering, not general OVS meter offload
or OVN/VPC forwarding.

Firmware statistics queries support `QUERY_VPORT_COUNTER` and read-only PPCNT
IEEE 802.3, RFC 2863, RFC 2819, per-priority, and physical-error groups. Counters
track successful software packet transfers per function, including Ethernet
unicast/multicast/broadcast classes and VLAN PCP before receive VLAN stripping.
Vport read-and-clear leaves PPCNT totals intact. These counters are independent
of optional profiling. PHY errors, collisions, and pause events remain zero
because the model does not simulate them; unsupported register groups and PPCNT
writes still return errors. These are software-function statistics, not measurements
of a physical wire.

The authenticated packet transport carries Ethernet frames tagged by function.
Each frame uses one atomic message within the core's 10 KiB peer message
limit, including its 16-byte function header. Oversized frames are rejected;
there is no transport fragmentation or reassembly. Rebuild and restart all
peers together when upgrading from the fragmented transport. Packet mailbox version 3 requires rebuilding the device and DPU
backend together; an old mailbox version is rejected.
With the packet DMA helper installed, feature-negotiated receive and transmit
batches transfer up to 16 frames per synchronous DMA operation. Each frame
retains its function and remains a separate peer datagram. Transmit completion
reports the accepted prefix; the backend retains unsent frames under
backpressure. Older helpers fall back to single-frame transmission. Set
`VM_MLX5_PACKET_TX_BATCH=0` in the backend service environment to compare that
path without rebuilding the device.
The device uses the framework event API: SQ doorbells schedule the addressed
queue, peer notifications announce packets and capacity, and CQ rearming
resumes queues blocked on completions. SF work shares a bounded PF dispatch
budget; VF work executes in its own DMA context. Idle interrupt inspection
does not scan queue memory.
Host PF/VF frames travel directly to the DPU client's firmware FDB, which
delivers them through native representor receive queues. Representor transmit
rules select the corresponding host function's independent DMA context. The
driver identifies these remote ports as `c1pf0` and `c1pf0vfN`; interface names
remain OS policy. Configure their software OVS membership in the DPU OS.
Trusted-host mode also permits the host PF to configure VF MAC addresses and
function GUIDs through native vport commands; zero-trust
mode rejects those remote-function writes. The authority pushes committed
configuration generations to attached clients, so revoking host privilege is
checked on subsequent native commands without resetting the device. Protected
writes are denied while the authority is disconnected or being rediscovered.
Linux caches capabilities when its driver starts; granting privileges may
require restarting that driver to expose its administrative operations.
The DPU retains e-switch ownership. Linux operations that require the host to
own that switch, including `ip link set PF vf N state ...`, remain unavailable
from the host.

The DPU service exposes independent uplink TAPs: `mlx5d0` for `dpu` (p0),
and `mlx5b0` for `dpu-b` (p1). The packet BAR derives the origin from authenticated
peer membership and routes replies by the same identity; Ethernet bytes are
unchanged. Register `0x58` advertises the secondary PF's function count (zero
on older devices). Its existing
`mlx5hN` TAPs are unused by the native representor path. TAPs are nonpersistent
and owned by the backend process. Addresses and uplink policy belong to the OS.
The service consumes packets arriving while a TAP is down as
ordinary packet loss; errors on an active TAP remain terminal.

`mlx5-backend agent --bar RESOURCE0 --packet-bar RESOURCE1 --networking ovs`
queries firmware at startup and on generation changes. The systemd service has
no database. Restarting it recreates the effective TAPs and their bridge
membership. Use `--networking none` for externally managed membership.
The legacy `linux` backend configures TAP bridges only; it does not enable
native representor attachment to a Linux bridge. `mlx5-backend query --bar RESOURCE0` displays the same
snapshot while the agent runs.

The server exposes a level-triggered INTx interrupt through Linux
`uio_pci_generic`. The service loads that module, binds only the server PCI
function, and waits on its UIO descriptor and TAP readiness. Generation-based
acknowledgments preserve notifications arriving during a drain. The firmware
worker waits on peer changes; neither it nor the packet service uses a periodic
packet timer. Initial firmware discovery and bounded management-command
timeouts remain separate startup/control operations.

Firmware uses the logical device's `VMD.FS()` namespace. Core tests
verify retention after removing a VM attachment; the public stack CLI still
needs a DPU-only replacement operation. Removing the logical device with stack
teardown deletes its state. New devices initialize once in zero-trust mode. Missing previously
initialized or corrupt state fails closed. Official management tools continue
working while the DPU OS service is stopped, provided the server attachment runs.

Unimplemented commands and offloads fail explicitly. This model does not yet
provide RDMA, RShim, or complete hardware
statistics. The [official MFT workflow](standalone/MFT.md) installs unchanged
vendor binaries in both guests. The device implements their PCI VSC/ICMD path
and the register/NVConfig subset for `mlxprivhost` mode and `mlxconfig`
`INTERNAL_CPU_MODEL`, `NUM_OF_VFS`, and `SRIOV_EN`. Privilege uses the same
authority as the custom control protocol. Individual BlueField restriction
flags are rejected until their enforcement exists. Saved `NUM_OF_VFS` and
`SRIOV_EN` take effect on host VM restart. The maximum is 16 VFs, with capacity
for two in the factory configuration. Effective PCI capacity and DPU TAPs
follow those settings. Firmware identity remains `VMCTL_SOFTWARE`.

## Profiling

Set `VM_MLX5_PPROF=1` in the environment of the `vm` command that starts the
VMs to enable device profiling, for example:

```sh
VM_MLX5_PPROF=1 vm stack up -f vm.yaml
```

An already running QEMU process retains its current device library and settings.
Each process reports `mlx5 pprof pid=... port=... url=http://127.0.0.1:...`
in its QEMU log when the attachment starts (`runtime.log_path` in
`vm ps --format json`). The host client has its
own endpoint; DPU client and server attachments in one QEMU process share one
endpoint. VFs do not create more listeners. Profiling is disabled by default,
and descriptor generation never starts it.

Use the reported URL on the machine running QEMU, or forward its port over SSH:

```sh
ssh -N -L 6060:127.0.0.1:REPORTED_PORT spark
```

In another terminal, capture profiles with the Go tools or save them locally:

```sh
go tool pprof 'http://127.0.0.1:6060/debug/pprof/profile?seconds=30'
curl --fail 'http://127.0.0.1:6060/debug/pprof/heap' -o heap.pprof
curl --fail 'http://127.0.0.1:6060/debug/pprof/allocs?seconds=30' -o allocs.pprof
curl --fail 'http://127.0.0.1:6060/debug/pprof/mutex?seconds=30' -o mutex.pprof
curl --fail 'http://127.0.0.1:6060/debug/pprof/block?seconds=30' -o block.pprof
curl --fail 'http://127.0.0.1:6060/debug/pprof/trace?seconds=1' -o trace.out
curl --fail 'http://127.0.0.1:6060/debug/mlx5/stats' -o packet-stats.json
```

Packet statistics are enabled with the same profiling setting. Each attachment
has a process-local ID and separate groups for PFs, VF function IDs, SF function
IDs, transport functions and router channels. Counters distinguish dropped
frames (including missing receive buffers, full receive completion queues and
software queue overflow) from backpressure attempts that retain a packet for
retry. They also report software queue depth and its observed maximum; these
are not the guest's DMA ring capacities. RX packet/byte totals count successful
receive completions and TX totals count frames accepted from a send queue.

Take before/after snapshots for a benchmark. Counters and queue maxima survive
device/function resets for the attachment's lifetime; `resets` identifies those
transitions. Closing the attachment removes its statistics. Snapshots sample
atomic values independently and never access guest memory. Disabled profiling
allocates no counters. OS/OVS socket drops and packets rejected outside these
instrumented queues still require host and guest counters.

`goroutine` and `threadcreate` snapshots are also available. Timed captures use
integer durations from 1 to 60 seconds; traces are limited to 5 seconds. CPU,
mutex and block captures default to 30 seconds; traces default to 1 second.
Overlapping timed captures return HTTP 409. Mutex sampling (one in five events)
and block sampling (one millisecond rate) are enabled only during their respective
captures. Canceling a request or closing the final attachment ends its capture
and restores sampling. No device profile files are written to the host filesystem.

The listener is an opt-in local debugging interface, accessible to other local
processes. Profiles describe the shared Go runtime inside QEMU, including all
mlx5 attachments in it. CPU capture temporarily enables Go's `SIGPROF` handling
for the shared library; do not run another process-wide CPU profiler concurrently.
Use host and guest measurements alongside pprof to investigate QEMU/KVM, OVS and
scheduler costs outside this Go runtime. Compare final performance with profiling
disabled, since sampling itself adds overhead.

## Verification

The [native representor qualification](standalone/MFT.md#native-representor-merge-qualification-2026-09-23)
passed firmware state/reset checks, all 16 VF bindings, PF/VF forwarding, jumbo
packets, isolation, VF recreation and OVS recovery. A separate fresh stack
passed all 63 native SF activations and forwarding/recreation. Direct
Linux-bridge attachment remains unsupported. The
older PF/VF results below used the legacy TAP path and do not establish native
Linux-bridge support.

The [Spark run with main's installed runtime](standalone/MFT.md#spark-main-runtime-and-16-vf-verification-2026-09-20)
passed the complete official MFT workflow, including 16-VF enumeration,
VF0/VF15 traffic and isolation, restoration to two VFs, and PF/VF Linux
bridge and OVS recovery. The DPF example conversion is a separate follow-up;
standalone DPDK packet queues are supported, but native vendor DPF/HBN
acceptance is still pending. The DPF startup script loads `mlx5_ib` before
switchdev so both PF verbs ports exist. Kernel UMR memory registration accepts
zero-filled 64-byte translation padding without expanding a key's bounds;
errored registration queues deliver flush completions so the driver can recover.

The tested vendor OVS 3.4.0040 build uses its DOCA provider for `dpdk` ports.
With these fixes, the private DPU probe attaches the PF to DPDK and advances
to DOCA flow-port creation, which fails querying the eSwitch manager's vport
metadata ID. This is not a general DPDK dependency on DOCA. The vendor-installed
OVS remains the integration target; an upstream-only test does not establish
DPF acceptance. Keep the existing system-port translation until vendor OVS,
HBN/SFC reconciliation, tenant traffic/isolation, and restart recovery pass.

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
go -C devices/mlx5 test ./...
go test ./pkg/device/native ./internal/devicecore ./internal/clients/qemu
go -C devices/mlx5 test -race ./...
go test -race ./pkg/device/native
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
