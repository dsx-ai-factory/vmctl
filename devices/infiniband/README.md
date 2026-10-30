<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# InfiniBand device proposal

This directory holds the implementation proposal and acceptance plan for
software InfiniBand (IB) emulation in vmctl. It follows the structure of the
[original RShim proposal][rshim-proposal]. This change contains documentation
only; no runnable IB device, stack fixture, or passing IB test is claimed.

The first acceptance target is two Linux VMs with modeled mlx5-compatible host
channel adapters (HCAs), an unmodified OpenSM subnet manager, and stock
`mlx5_core`, `mlx5_ib`, and rdma-core software. Applications must transfer and
validate data through the emulated HCAs without physical InfiniBand hardware.
The target is functional driver, protocol, and application testing; hardware
throughput, latency, and full adapter equivalence are outside this proposal.

## Findings

Investigation used vmctl revision `47d0263b`, the existing
[mlx5 device](../mlx5/README.md), and the native device SDK. Linux v6.12 is an
initial source-layout reference, consistent with the mlx5 README; the actual
guest kernel and userspace compatibility baseline must be pinned before
implementation acceptance.

### Existing mlx5 support provides infrastructure, not IB transport

The mlx5 model already implements PCI discovery, firmware command mailboxes,
DMA, memory keys, protection domains, doorbells, completion/event queues, and
MSI-X. Those mechanisms are useful foundations. Its
[capability profile](../mlx5/model/commands.go) selects Ethernet, however, and
its [kernel QP path](../mlx5/model/umr_qp.go) implements registration-only queues.
The [P_Key query](../mlx5/model/verbs.go) serves the Ethernet verbs profile.
These paths do not implement IB reliable-connected or unreliable-datagram
traffic. Opening a verbs context or registering memory is insufficient evidence
of RDMA data transfer.

Linux's [mlx5 IB driver][linux-mlx5-ib] selects its link layer and initialization
paths from firmware capabilities. An IB profile therefore needs consistent
PCI identity, capability queries, HCA/port queries, GUID/GID/P_Key tables, queue
commands, and asynchronous events. Merely changing the reported port type
does not establish compatibility with the unchanged driver or libmlx5 provider.

### InfiniBand also needs subnet management

[OpenSM][opensm] provides the subnet manager and subnet administrator that
initialize an IB subnet. Even a direct connection between two HCAs needs
management behavior: discovery, local identifier (LID) assignment, partition
configuration, and port activation. The [mlx5 MAD path][linux-mad] is a source
reference for the adapter's handling of management datagrams.

The emulator must expose a subnet management agent (SMA) and support the QP0
subnet-management and QP1 general-management traffic required by the selected
driver/OpenSM combination. Cold-start ports must advance through real
management operations; hard-coded LIDs or an unconditional `ACTIVE` result
would bypass the behavior this fixture is intended to test.

### vmctl's network attachment is Ethernet

The SDK's [PacketNetwork](../../pkg/device/network.go) carries complete Ethernet
frames. Existing bridges, TAPs, and mlx5 representors do not supply an IB fabric.
The [Peers capability](../../pkg/device/device.go) instead provides authenticated,
bounded messages between attachments of one logical device. It is a candidate
carrier for a virtual IB cable, with explicit handling for admission failure,
disconnect, and its 10 KiB message limit. Acceptance into a peer queue is not a
remote RDMA completion.

## Proposed scope and boundaries

### Adapter and fabric architecture

Start with one isolated logical device representing a two-ended virtual cable
on one vmctl daemon. Each of its two fixed attachments exposes one single-port HCA PF
to a different VM. Give each HCA distinct, stable node and port GUIDs and its
own queues, memory keys, protection domains, and DMA capability. Shared cable
membership must not imply shared adapter identity or guest-memory authority.

Provide a dedicated IB device entrypoint/profile and reuse the common mlx5
command, DMA, and queue machinery where its semantics match. Keep the IB
transport and management implementation explicit, and retain regression
coverage for the existing Ethernet profile. Choose the PCI generation and
hardware descriptor together: [native registration](../../pkg/device/native/native.go)
requires metadata and runtime hardware to agree. Final source placement and
shared-package extraction belong to the first implementation design.

```mermaid
flowchart LR
    A["VM A: application / libibverbs / libmlx5"] --> KA["mlx5_core + mlx5_ib"]
    KA --> HA["Emulated HCA A: PCI / queues / DMA / SMA"]
    HA <-->|"IB packets over authenticated device peers"| HB["Emulated HCA B: PCI / queues / DMA / SMA"]
    HB --> KB["mlx5_core + mlx5_ib"]
    KB --> B["VM B: application / libibverbs / libmlx5"]
    SM["OpenSM in VM A"] -->|"ib_umad / management QPs"| KA
```

Carry the supported IB packet headers and payloads in a versioned internal
envelope, including endpoint identity and connection generation. Validate LIDs,
QP numbers, partition keys, lengths, and packet sequence numbers at the receiver.
Segment RC messages at the negotiated IB MTU; each UD datagram must fit its
supported MTU without segmentation. Each packet plus envelope must fit the peer
limit. Bound outstanding packets, retries, reassembly, and queued bytes.
Reserve progress for management traffic under data load. A reliable underlying
socket must not replace IB acknowledgements, retries, or duplicate suppression.

All guest-memory access must use the owning function's SDK DMA capability from
frontend callbacks. Peer workers and timers enqueue bounded work and notify the
frontend; they cannot access guest memory directly. The destination HCA validates
the remote key, protection domain, permissions, and range before copying data.
Memory contents must be visible before the corresponding successful completion.
Preserve DMA errors, including possible partial transfers, instead of completing
failed work successfully.

Persist endpoint identity and configuration through device-owned storage.
Queues, registrations, retry state, and in-flight transfers are volatile.
Reset or reconnection must invalidate old resources and reject stale traffic;
it must not replay an earlier transfer into a newly registered buffer.
Application recovery creates fresh resources after the affected QPs fail.

This initial topology uses existing device bindings and adds no stack YAML
fields. Multi-node switches, dynamic fabric membership, and cross-host fabric
qualification need separate designs. Any required SDK extension must be reviewed
before implementation. A stack schema change requires the repository author's
explicit approval of the exact shape and compatibility behavior under
[repository guidance](../../AGENTS.md#stack-yaml-schema).

### Initial compatibility contract

The first complete milestone should cover:

- Stock-driver discovery and truthful capabilities, including enforced limits
  for ports, QPs, CQs, memory registrations, scatter/gather entries, and MTU.
- OpenSM discovery and activation of the direct-connected pair: required
  directed-route/LID-routed management requests, NodeInfo/NodeDescription,
  PortInfo, GUID/P_Key tables, and port-change events. Implement the firmware
  MAD/HCA-vport commands exercised by the pinned driver, with explicit errors
  for unsupported methods and attributes.
- Protection domains, registered guest memory, local/remote key validation,
  queue creation/destruction, and legal QP transitions from RESET through INIT,
  RTR, and RTS, plus error/reset handling. The initial memory model uses pinned
  guest CPU-memory buffers; [MR access flags][reg-mr] control access.
- Reliable Connected (RC) SEND/RECV, RDMA READ, and RDMA WRITE; Unreliable
  Datagram (UD) unicast SEND/RECV and address handles. Implement the required
  [work-request semantics][post-send], scatter/gather, negotiated inline data,
  signaled/unsignaled work, and both polled and event-driven completions.
- RC packet sequencing, acknowledgements, bounded retries, receive-not-ready
  (RNR) handling, timeout/error completions, and flush behavior. UD must retain
  datagram loss semantics. Neither transport may report unperformed work as
  successfully received by the peer.
- P_Key membership enforcement, UD Q_Key checks, per-HCA resource ownership,
  bounded backpressure, basic traffic/error counters, and structured diagnostics
  identifying the endpoint, QP, operation, and underlying failure.

IP over InfiniBand (IPoIB) and RDMA connection management are the next milestone.
They add multicast membership/forwarding, the subnet-administrator records needed
for address/path resolution, kernel `ib_ipoib`, and connection/rejection/
disconnect handling. The first RC tests can exchange QP metadata over management
Ethernet without these features. That bootstrap does not make the data transport
RoCE or establish RDMA-CM compatibility.

Initially exclude RoCE, SR-IOV/SFs, dual-port/VPI switching, UC/XRC/DC transports,
shared receive queues, remote atomics, memory windows, on-demand paging,
GPUDirect RDMA, GPU/NCCL qualification, physical-fabric interoperability,
live migration, and physical link/congestion/performance modeling. Advertise
only implemented capabilities. If the pinned stock driver's initialization
requires a deferred resource, implement its required subset explicitly or revise
the milestone; do not satisfy probing with fabricated success. RShim remains
available for separate DPU provisioning workflows but is not an IB prerequisite.

## Implementation sequence

1. **Freeze the compatibility profile.** Select the mlx5-compatible PCI
   generation, guest architecture, kernel, rdma-core/libmlx5, OpenSM, and perftest
   versions. Record image digests and capture initialization/management commands.
   Inventory required firmware commands and WQE/CQE layouts against the selected
   sources. Resolve the shared-code and two-attachment package layout.
2. **Bring up the HCA frontend.** Implement identity, IB capability/port queries,
   resource ownership, and interrupts. Verify unmodified drivers bind and expose
   real verbs and management interfaces. Keep absent fabric state observable.
3. **Bring up the virtual cable and subnet.** Add packet framing, SMA/MAD support,
   management queues, and port events. Let stock OpenSM discover both endpoints,
   assign addressing, and activate the ports. Test disconnect/reconnect before
   adding application traffic.
4. **Implement and qualify verbs.** Add registration and RC/UD data paths, remote
   access checks, completions, ordering, retries, and error behavior. Run the
   initial acceptance gates below with integrity checks and fault injection.
5. **Add IPoIB and RDMA CM.** Qualify multicast, address/path resolution, stock
   IPoIB networking, and `rping`, independently of the direct-verbs milestone.
6. **Add application profiles.** Pin selected UCX/MPI and Kubernetes RDMA
   workflows, then extend capabilities only as those workflows require.
   SR-IOV isolation and multi-node fabric/switch management have separate gates.

## Testing use cases and success criteria

All gates below are **planned and not run**. Initial support requires gates
IB-01 through IB-08; later gates expand the compatibility claim independently.
Every run must distinguish passed, failed, skipped, and blocked prerequisites.

| Gate / use case | Required evidence |
|---|---|
| IB-01: driver discovery | Two unmodified guest driver/provider stacks bind; `ibv_devinfo` reports `InfiniBand`; real sysfs, uverbs, and umad interfaces exist; GUIDs are distinct and stable across VM restart; reported limits match enforcement. |
| IB-02: subnet bring-up | With no SM on a fresh subnet, ports do not claim configured ACTIVE state. Stock OpenSM discovers both HCAs and assigns usable LIDs/P_Keys before activation. Port queries and SM logs agree. Link reconnect and SM resweep recover without editing guest status. |
| IB-03: RC and UD messaging | Content-validated RC ping-pong and a UD probe pass bidirectionally, using polling and completion events. Exercise zero-length and boundary-size messages where supported, packet/page crossings, multiple SGEs, queue wrap, and concurrent QPs. UD loss must not appear as successful remote receipt. |
| IB-04: remote memory | A verbs probe verifies complete buffers after RDMA READ/WRITE, ordering, unaligned/page-crossing accesses, and completion status. `ib_read_bw`/`ib_write_bw` add stock-tool smoke coverage; bandwidth output alone is not integrity evidence. |
| IB-05: protection and isolation | Invalid/stale lkeys/rkeys, wrong PDs, missing access permissions, overflowing/out-of-range addresses, incompatible P_Keys, and wrong UD Q_Keys are rejected with appropriate errors/drops. Unauthorized memory remains unchanged and independent QPs continue. Two fabrics deliberately reusing LIDs/QPNs cannot exchange data or management requests. |
| IB-06: loss and resource limits | Inject packet loss, duplicates, malformed/out-of-order packets, full queues, CQ exhaustion, missing receives, and retry exhaustion. Check bounded resource use, no duplicate application delivery, appropriate completion or asynchronous errors (including CQ overrun), and recovery with fresh resources. Invalid QP transitions and unsupported commands fail explicitly. |
| IB-07: lifecycle and cleanup | Kill the verbs process, reset an HCA, reboot a VM, and disconnect/reconnect a peer during transfers. Old keys/packets cannot affect new resources; GUIDs persist; resource counts return to baseline; subsequent transfers pass. Restarting one fabric leaves another operational. |
| IB-08: coexistence | Run the existing mlx5 Ethernet regression/standalone workflows after common-code changes. Where a combined DPU fixture is used, retain its RShim provisioning/console checks. IB failures must not corrupt unrelated Ethernet or RShim devices. |
| IB-09: IPoIB and RDMA CM (later) | Stock `ib_ipoib` passes multicast join/leave, ARP/neighbor resolution, and IPv4/IPv6 integrity checks. `rping -V` validates transfers over IPoIB addresses; failed route/connection requests and disconnects produce the expected CM events. |
| IB-10: application integration (later) | A pinned CPU-buffer UCX/MPI workload verifies message/reduction results and proves use of the emulated IB device. A pinned Kubernetes RDMA plugin workflow discovers/allocates the device, performs pod-to-pod verbs transfers, and cleans up on pod restart. TCP fallback or device enumeration alone cannot pass these gates. |
| IB-11: virtual functions and larger fabrics (later) | Stock PF/VF drivers and selected Kubernetes SR-IOV workflows verify VF creation, GUID/P_Key policy, allocation, teardown, and isolation. A separate switch model passes discovery/routing and multi-node fault tests before larger-fabric support is claimed. |

Stopping OpenSM on an already configured subnet does not necessarily stop
existing traffic. Test cold-start dependence on the SM separately from SM
restart/resweep and from actual link loss; do not invent an SM-liveness-based
data-path failure.

### Planned guest smoke test

Provide a dedicated standalone fixture with two HCA guests and separate
management Ethernet. Run one pinned OpenSM instance bound to the chosen port,
and wait for both IB ports to become ACTIVE. Discover actual device names;
`mlx5_0` below is an example. These are future guest checks, not a launch recipe
for a device that already exists.

```sh
# Both guests: verify the selected device and link layer.
ibv_devinfo -d mlx5_0

# Server guest.
ibv_rc_pingpong -d mlx5_0 -i 1 -c -s 4096 -n 1000

# Client guest: replace the address with the server's management IP.
ibv_rc_pingpong -d mlx5_0 -i 1 -c -s 4096 -n 1000 <server-management-ip>
```

The stock [RC ping-pong tool][rc-pingpong] uses TCP for initial endpoint exchange;
its payload travels through the selected RC QPs. `-c` enables buffer checking.
Repeat with `-e` on both sides for completion events and with supported sizes
around MTU/page boundaries. The acceptance harness must enforce deadlines,
check both exit statuses and expected transfer counts, and retain both logs.

After IB-09, use [rping][rping] with `-V` and bounded message counts over the
guests' IPoIB addresses. Keep [perftest][perftest] RDMA-CM mode (`-R`) behind that
gate. Check the pinned tool's dependencies before enabling additional test
modes: its current data-validation mode requires atomic operations, which this
initial profile defers. Use a content-validating verbs probe for initial
READ/WRITE acceptance instead.

### Validation and evidence

Add model tests for wire layouts, state transitions, resource ownership, DMA
bounds, key reuse, retries, and completion ordering; use deterministic fault
injection and fuzz malformed command/packet inputs. Native frontend tests cover
callback/DMA rules and interrupts. These support, but do not replace, stock
guest-driver acceptance.

Keep core IB fixtures with their device or integration owner, following
[core device acceptance](../../integration/tests/devices/README.md). The existing
`devices` acceptance case tests the simple device and does not validate IB.
DPF/NICo application labs now live in [vmctl-examples][examples]; select and pin
their actual workflows before claiming related integration coverage.

Follow the [VM testing rules](../../AGENTS.md#vm-operations) for checkout-dependent
work: use the disposable nested-KVM development environment, verify matching
client/daemon and KVM readiness, invoke `vm` through PATH, and remove every
created VM/device on success or failure. Pin guest images and dependencies;
keep image build contexts self-contained and reuse valid build caches.

For each gate, retain vmctl/device revisions, image digests, host/guest
architectures, kernel/module and tool versions, topology, GUID/LID/P_Key state,
selected capabilities, exact commands, deadlines, exit codes, kernel/SM/device
logs, payload checks, and cleanup inventories. Record reports per test and retain
failed runs. Functional results apply to the tested profile; emulator timings
do not qualify physical hardware performance.

## Remaining design decisions

- Which adapter generation and pinned Linux/rdma-core/OpenSM combination is the
  smallest useful baseline, and which mandatory probe resources does it require?
- Which mlx5 components can be reused directly, and which need an explicit
  Ethernet/IB separation without changing existing device behavior?
- What exact management attributes, MTUs, resource quotas, timeout policy, and
  counters will the first profile expose, and how will unsupported requests fail?
- Can the two-ended peer transport meet management progress and retry needs
  within current SDK bounds, or is a narrowly scoped SDK change necessary?
- Which named UCX/MPI, Kubernetes, or DPU workflow should drive the next
  milestone after standalone verbs and IPoIB/CM acceptance?

This investigation reviewed source and documentation only. No VMs were launched,
no IB device was implemented, and none of the proposed acceptance gates ran.

[rshim-proposal]: https://github.com/NVIDIA-dev/vmctl/pull/268/changes
[linux-mlx5-ib]: https://github.com/torvalds/linux/blob/v6.12/drivers/infiniband/hw/mlx5/main.c
[linux-mad]: https://github.com/torvalds/linux/blob/v6.12/drivers/infiniband/hw/mlx5/mad.c
[opensm]: https://github.com/linux-rdma/opensm
[reg-mr]: https://github.com/linux-rdma/rdma-core/blob/master/libibverbs/man/ibv_reg_mr.3
[post-send]: https://github.com/linux-rdma/rdma-core/blob/master/libibverbs/man/ibv_post_send.3
[rc-pingpong]: https://github.com/linux-rdma/rdma-core/blob/master/libibverbs/man/ibv_rc_pingpong.1
[rping]: https://github.com/linux-rdma/rdma-core/blob/master/librdmacm/man/rping.1
[perftest]: https://github.com/linux-rdma/perftest/blob/master/README
[examples]: https://github.com/NVIDIA-dev/vmctl-examples
