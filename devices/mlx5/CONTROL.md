<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Standalone firmware control

The standalone control path has no dependency on the DPF example. It provides
one persistent privilege mode, generation-checked updates, and a DPU backend
that serves authenticated client attachments through a custom PCI control BAR.
The NIC packet path is described in [README.md](README.md).

`mlx5.Setup` declares the `host`, `dpu`, and `server` roles. Host and DPU clients
have the existing mlx5 firmware BAR0 plus a control BAR1. The server has a
separate `1234:11f2` PCI function with control BAR0 and a separate packet BAR1; it does not bind mlx5.
The server obtains caller identity from the framework's peer membership.
Client request bytes contain no caller identity or privilege flag.

The [standalone stack](standalone/README.md) attaches one logical device three
times: host client, DPU client, and DPU server. Both DPU functions run in the
same guest. The framework persists one identity per port and supplies mutually
authenticated local peer connections. The production entrypoint is
`cmd/mlx5-device`. Cross-catalog pairing remains limited to two-port devices.

## State and process lifecycle

`mlx5-backend init` explicitly creates an owner-only SQLite database. Startup
with `serve` refuses missing or corrupt state and never initializes a default
mode. Initialization refuses to overwrite an existing database. The parent
directory must already exist; keep it private to the backend administrator.

`trusted-host` allows both client roles to change mode. In `zero-trust`, only
the DPU client may change it. Both clients may query. Each accepted mode write
increments the generation, and permission plus expected-generation checks are
part of the same database update. SQLite uses full synchronous commits before
the backend queues a successful response. An I/O failure terminates the backend
and is rendered at its process boundary; it cannot become a successful ACK.

This custom protocol changes mode immediately. It does not implement vendor
NVConfig, pending/next-boot values, or every BlueField privilege restriction.
Future privileged firmware operations must consult this authority too. The
mode database belongs to the logical device and must be retained across backend
restarts. Client-function reset clears only local registers and pending command
state. Reinstalling or deleting the DPU disk requires explicitly retaining or
restoring its firmware database; no external device-state export exists yet.

## Guest commands

Build with `just build`, and provision `mlx5-backend` and `mlx5-control` into the
guest's PATH. These programs access the simulated PCI functions inside guests;
they are not commands to run against physical mlx5 devices on the development
host. The control CLI is a bring-up tool, not a replacement implementation of
NVIDIA's vendor management commands.

Enable the server PCI function through its sysfs `enable` file before mapping
it. Select its actual resource path below; BDFs depend on the guest topology.

```sh
mkdir -p /var/lib/mlx5-backend/nic
chmod 0700 /var/lib/mlx5-backend/nic
mlx5-backend init --state /var/lib/mlx5-backend/nic/firmware.db --mode zero-trust
mlx5-backend serve --state /var/lib/mlx5-backend/nic/firmware.db \
  --bar /sys/bus/pci/devices/0000:01:00.0/resource0
```

The optional [systemd unit](guest/mlx5-backend@.service) runs one backend per
device instance. Install the backend under `/usr/local/bin`, install the unit,
and set `MLX5_SERVER_BAR` in `/etc/mlx5-backend/nic.conf`. Initialize its database
explicitly before starting `mlx5-backend@nic.service`. The unit does not choose
an initial mode or reset persisted state.

On an enabled client function, query before changing configuration:

```sh
mlx5-control query --bar /sys/bus/pci/devices/0000:01:00.0/resource1
mlx5-control set-mode --bar /sys/bus/pci/devices/0000:01:00.0/resource1 \
  --mode trusted-host --generation 1
```

The latter succeeds from the DPU client, or from a host already in trusted-host
mode, when generation 1 is current. The role comes from the attachment and
cannot be selected with a CLI option. BAR access holds an advisory exclusive
lock to serialize cooperating guest control processes.

A timed-out request may have been committed. The client abandons its local
mailbox state, and later responses cannot complete another request because
request IDs are random and matched exactly. Query state after recovery before
retrying a mutation. A client killed without cleanup may leave an outstanding
mailbox; reset that client function before using it again. The backend retains
an applied response while its outgoing queue is full, without applying the
mutation again. Reconnect/crash recovery provides current-state queries, not
durable replay of historical response IDs.

## Control BAR version 1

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

## Remaining NIC work

The stock-driver probe still stops at unimplemented `ACCESS_REG`; this control
increment does not add MSI-X, SR-IOV, packet queues, OVS configuration, or packet
forwarding. The server daemon currently applies only privilege mode. Real
PF/VF traffic through the DPU is tested by the standalone packet workflow;
see the [verification record](README.md) for the forwarding proof.
