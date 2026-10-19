<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Standalone firmware control

The standalone control path has no dependency on the DPF example. It provides
persistent privilege and NVConfig state, generation-checked updates, and a
device worker that serves authenticated client attachments. The DPU OS service
queries committed configuration and derives its networking from effective state.
The NIC packet path is described in [README.md](README.md).

`mlx5.Setup` declares the `host`, `dpu`, and `server` roles. Host and DPU clients
have the existing mlx5 firmware BAR0 plus a control BAR1. The server has a
separate `1234:11f2` PCI function with snapshot BAR0, packet BAR1, and reserved
BAR2; it does not bind mlx5. Client PFs expose a PCI vendor capability for MFT.
They also expose standard read-only PCI VPD containing the same device-owned
serial number. The server and VFs do not declare VPD.
The server obtains caller identity from the framework's peer membership.
Client request bytes contain no caller identity or privilege flag.

The [standalone stack](standalone/README.md) attaches one logical device three
times: host client, DPU client, and DPU server. Both DPU functions run in the
same guest. The framework persists one identity per port and supplies mutually
authenticated local peer connections. The production entrypoint is
`cmd/mlx5-device`. Cross-catalog pairing remains limited to two-port devices.

## State and process lifecycle

Every attachment declares `Setup.UseFilesystem()` and obtains `VMD.FS()`
in `OnAttach`. A worker resolves shared boot parameters and identity locally
under an advisory filesystem lock. Host enumeration never waits for a firmware
socket. The server worker owns later management writes to `firmware.json`.
Storage remains outside VM disks and immutable packages. Missing previously
initialized or corrupt state fails closed. Metadata generation performs no I/O.

The shared `privilege_mode`, `num_vfs`, and `sriov_enabled` parameters own these
settings for every attachment. Both clients may query them; contradictory guest
writes are denied, including DPU writes. An authorized write of the already
configured value is idempotent. Parameter changes use `vm stack up`, which stops
all attachments before applying the new values and restarting them. See
[defaults and legacy migration](README.md#device-boot-parameters).

Each accepted persistent change writes a complete snapshot, syncs it, atomically
renames it, and syncs its directory before replying. A persistence failure is
terminal and cannot become an ACK. Storage I/O runs outside frontend callbacks.
Snapshots are limited to 1 MiB. Version 4 records parameter ownership; older
version 3 snapshots migrate after checking any omitted non-default settings.

PCI capacity is resolved from parameters before enumeration, including deliberate
zero or disabled configurations. Firmware current, next-boot, and factory queries
report the same configured values. Reset does not depend on the firmware server
and does not change parameter-owned settings. The DPU agent observes generation
and reconciles effective TAPs. Internal CPU mode remains stored but does not
change CPU topology.

The DPU systemd service owns no firmware database. Its absence stops packet
processing, while firmware commands continue through the running server model.
Core device storage survives removal of a VM binding. The current CLI refuses
`vm rm` for a stack-owned VM, so a stack-aware replacement operation is still
required to verify complete DPU OS replacement through the public workflow. `vm stack down` explicitly removes
the logical device and deletes its state. Do not use stack teardown for an OS-only
replacement.

The former guest-database `init` and `serve` commands have been removed. The
prototype SQLite format has no automatic migration to the new device snapshot.
An existing `firmware.db` prevents factory initialization; it is never replaced
silently. Deploy this revision with a fresh logical device.

## Guest commands

Build them from the mlx5 module with
`go -C devices/mlx5 build -o "$PWD/build/mlx5/" ./cmd/mlx5-control ./cmd/mlx5-backend`,
and provision `mlx5-backend` and `mlx5-control` into the guest's PATH. These programs access the simulated PCI functions inside guests;
they are not commands to run against physical mlx5 devices on the development
host. The control CLI is a bring-up tool, not a replacement implementation of
NVIDIA's vendor management commands.

Enable the server PCI function through its sysfs `enable` file before mapping
it. Select its actual resource path below; BDFs depend on the guest topology.

```sh
mlx5-backend agent --bar /sys/bus/pci/devices/0000:02:00.0/resource0 \
  --packet-bar /sys/bus/pci/devices/0000:02:00.0/resource1 --networking linux
mlx5-backend query --bar /sys/bus/pci/devices/0000:02:00.0/resource0
```

The [systemd unit](guest/mlx5-backend@.service) runs the agent. Install the binary
under `/usr/local/bin` and set `MLX5_SERVER_BAR` and `MLX5_PACKET_BAR` in
`/etc/mlx5-backend/nic.conf`. No initialization command is needed in the guest.
The standalone installer enables the server function before every service start.
Linux bridges are `br-mlx5` for the host PF and `br-mlx5-1`/`br-mlx5-2` for VFs.
The OS supplies uplinks and IP addressing. Select `--networking ovs` to use OVS
bridges, or `none` when another service owns membership.

Snapshot readers can share BAR0 with the agent. They compare generation before
and after reading to reject a mixed snapshot. Missing firmware is retried;
invalid configuration or a failed authority is terminal. The agent does not
forward from guessed or stale defaults while configuration is unavailable.

On an enabled client function, query the configured privilege mode:

```sh
mlx5-control query --bar /sys/bus/pci/devices/0000:01:00.0/resource1
```

Change privilege mode with the device's `privilege_mode` parameter. The existing
`set-mode` wire operation remains available for compatibility, but contradictory
requests are denied. The role comes from the attachment and cannot be selected
with a CLI option. BAR access holds an advisory exclusive lock to serialize
cooperating guest control processes.

A timed-out request may have been committed. The client abandons its local
mailbox state, and later responses cannot complete another request because
request IDs are random and matched exactly. Query state after recovery before
retrying a mutation. A client killed without cleanup may leave an outstanding
mailbox; reset that client function before using it again. The backend retains
an applied response while its outgoing queue is full, without applying the
mutation again. Reconnect/crash recovery provides current-state queries, not
durable replay of historical response IDs.

## Client control BAR version 1 (and legacy server mailbox)

Registers and 32-byte messages are little-endian. Register accesses use aligned
64-bit reads/writes; input/output buffers additionally accept aligned 1/2/4-byte
accesses. Invalid accesses are inert. These are polling mailboxes with one
outstanding operation per attachment, separate from mlx5 DMA command queues.

| Offset | Register | Meaning |
|---|---|---|
| `0x00` | Identity | Read-only `0x000000014d4c5835` |
| `0x08` | State | Idle=0, busy=1, ready=2, fault=3; reading polls bounded peer queues |
| `0x10` | Doorbell | Submit=1; client acknowledge=2; client abandon=3 |
| `0x18` | Caller | Client's own role, or server's authenticated current caller |
| `0x20` | Result | Last local peer-queue result; queued is not remote delivery |
| `0x28` | Attachment | Read-only host=1, DPU=2, server=3 |
| `0x100` | Input | Client writes request; server reads the delivered request |
| `0x200` | Output | Server writes response; client reads the delivered response |

Messages contain version at byte 0 (u16), operation at 2 (u16), status at 4
(u32, zero in requests), request ID at 8 (u64), generation at 16 (u64), mode at
24 (u32), and reserved zero bytes at 28. Query=1, set-mode=2. Query requests have
zero mode/generation. Mode is trusted-host=1 or zero-trust=2. Response status is
OK=0, denied=1, conflict=2, invalid=3, unavailable=4. Source and destination
identity are carried by the framework, outside guest messages.

## Vendor management compatibility

Stock-driver initialization, MSI-X, SR-IOV, and PF/VF packet forwarding are
implemented and tested by the [standalone workflow](standalone/README.md).
Official MFT tools use a separate PCI VSC/ICMD interface that reaches the same
device worker through authenticated peers. Their privilege TLV reports the configured mode, and conflicting writes are
denied, so both interfaces observe one mode and generation.
The [MFT workflow](standalone/MFT.md) documents the implemented register subset,
permissions, persistence checks, and parameter updates and remaining limitations.

## Server snapshot BAR revision 3

The server's current BAR0 is read-only. All fields use aligned little-endian
64-bit accesses. Reading generation latches an immutable snapshot. Readers
must read generation again after the remaining fields and retry if it changed.

| Offset | Meaning |
|---|---|
| `0x00` | Signature `0x3347464335584c4d` (`MLX5CFG3`) |
| `0x08` | Initializing=0, ready=1, failed=2 |
| `0x10` | Committed configuration generation |
| `0x18` | Trusted-host=1, zero-trust=2 |
| `0x20` | Saved PCI settings: VF count in bits 0–15, SR-IOV enable in bit 32 |
| `0x28` | Effective PCI settings with the same encoding |
| `0x30` | Persistent device identity (nonzero 32-bit generated MAC prefix) |
| `0x38`–`0x57` | Immutable ASCII serial: 26 bytes followed by six zero bytes |
| `0x58` | Optional factory MAC: six bytes followed by two zero bytes; zero uses the generated prefix |

BAR1 retains the packet interface; BAR2 is reserved and inert. Guests cannot
write a fabricated firmware response through either the snapshot or reserved BAR.

## Server packet BAR revision 3

BAR1 reports signature `0x00000003504b5435`. Packet and backend binaries must
use the same revision. Existing packet data, routing and submission registers
retain their layout. Two aligned little-endian 64-bit registers drive INTx:

| Offset | Access | Meaning |
|---|---|---|
| `0x48` | Read | Current notification sequence |
| `0x50` | Write | Acknowledge a previously observed sequence |

INTx remains asserted while the current sequence differs from the acknowledged
sequence. Packet arrivals, peer/capacity changes and firmware publications
advance it. Reset requests reconciliation. A stale or future acknowledgment
cannot clear a newer event.

The backend reads the sequence before reconciling configuration and draining
packets, then acknowledges that sequence. It unmasks the PCI INTx disable bit
and blocks on the UIO interrupt descriptor together with ready TAP descriptors.
The `uio_pci_generic` kernel handler masks each delivered interrupt until this
unmask. A concurrent device event remains asserted and wakes the next wait.
TAP input is omitted from the wait set while an earlier outgoing frame awaits
transport capacity; a blocked TAP output is included for writable readiness.

### Optional bulk packet DMA

The server advertises DMA buffers through bit 0 of the feature register. All
registers below are aligned little-endian 64-bit values; an older server reads
zero at the feature offset and continues using the existing packet data window.

| Offset | Access | Meaning |
|---|---|---|
| `0x60` | Read | Features: bit 0 enables packet DMA |
| `0x68` | Write | TX buffer DMA address; zero selects the legacy data window |
| `0x70` | Write | RX buffer DMA address; zero disables RX fetch |
| `0x78` | Write | Write 1 to copy the pending RX frame into the RX buffer |
| `0x80` | Read | RX fetch result: 1 means copied successfully |

TX submission reads the complete frame from the TX buffer in one device memory
operation. RX fetch copies the complete pending frame in one operation and
leaves it pending until the existing RX acknowledgment. Routing tags and queue
backpressure are unchanged. DMA occurs synchronously during doorbell handling,
never from a peer notification.

The `mlx5_packet_dma` guest module binds the server PCI function and provides
the UIO interrupt plus an exclusive `/dev/mlx5-packet-<BDF>` endpoint. It owns
one coherent buffer per direction. Closing the endpoint revokes the addresses
with a register readback before freeing memory. Userspace reads and writes the
endpoint; no userspace physical addresses are exposed.

`mlx5-backend` automatically uses this endpoint when available, falling back to
the payload window when unavailable. Transport selection has no environment
overrides; the TAP and OVS forwarding paths are unchanged.
The DPU image installs the module through DKMS and loads it before the backend.

The private OVS wire interfaces `p0virt` and `p1virt` must have GRO disabled.
They carry individual Ethernet frames; the mailbox does not carry GSO metadata.
Receive coalescing can otherwise turn valid VXLAN/TCP bursts into packets larger
than the mailbox frame limit, losing traffic between the wire ingress and the
backend TAP. `mlx5-backend-network` disables GRO before attaching those wires on
every backend start. This leaves tenant and HBN offload settings unchanged.

## Persisted identity

Parameter-controlled device firmware state uses JSON schema 4. Supported schema-3
snapshots migrate after validating explicit parameters for saved non-default
settings; migration preserves identity. Older unsupported prototype schemas
require a fresh device. See [device boot parameters](README.md#device-boot-parameters).

Each new logical device gets a
persisted random 32-bit MAC prefix and a serial consisting of `VM` followed by
24 uppercase hexadecimal digits from 96 random bits. MACs are `02:<identity bytes>:<function>`;
host PF is function 0, VFs are 1–32, and the DPU client is 255. Server snapshot
BAR offset `0x30` exposes the identity, and the private client configuration
protocol is `MLX5CFG4` (104 bytes, including the optional factory MAC).

The shared device parameter `mac` overrides the factory base address. Function
addresses add their function number to that base. The snapshot has an optional
`base_mac` field; unconfigured devices omit it and retain their generated MACs.
The authority persists parameter changes at startup before publishing readiness,
while vmctl coordinates a restart of every attached VM. Omitting `mac` retains
the saved identity. Guest MFT writes still cannot modify the factory MAC.
Standalone guest backends must include support for snapshot offset `0x58` to
consume a configured base MAC.

Both clients resolve the shared persisted identity locally before becoming ready and
cache an identical 128-byte VPD image. The standard records contain an identifier,
part number (`PN`), serial (`SN`), read-only checksum (`RV`), and end tag. Linux
exposes the records through `/sys/bus/pci/devices/<BDF>/vpd`. Reading VPD never
performs filesystem IO or DMA. Mode changes, NVConfig activation, function reset,
and server restart preserve the serial. `mlx5-backend query` reports it in its
`serial` field. No guest CLI or stack field sets the serial.

### Factory MAC queries

The management register path exposes the device-owned, persisted `MAC(0)` as
MGIR's manufacturing base MAC and the MNVDA base-MAC/GUID TLV (`0x00000002`).
The matching capability TLV (`0x00000003`) reserves the 256-address function
suffix range. GUID support is not advertised. Host and DPU queries report the
same board identity; factory and next-setting reads agree. These TLVs are
read-only, and NV configuration resets preserve the identity.

These encodings follow upstream mstflint's `FwCompsMgr::extractMacsGuids` and
`queryFwInfo` in
<https://github.com/Mellanox/mstflint/blob/master/fw_comps_mgr/fw_comps_mgr.cpp>.
The read-only firmware-component inventory (`MCAM`, `MCQS`, `MCQI`, and
`MQIS`) lets unmodified `flint -d <device> q full` reach those identity queries.
The software component reports version zero and `VMCTL_SOFTWARE`; firmware
burning and flash-image reads are rejected. The [MFT acceptance workflow](standalone/MFT.md#flint-firmware-inventory)
checks both clients, live interface MAC overrides, and guest resets. The NICo
lab wrapper remains pending separate provisioning qualification. No stack
fields or stored identity format change here; this reads the identity already
owned by the device.
