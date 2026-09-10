<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# BMC virtual media

The vm daemon exposes a small, generic BMC virtual-media API on host AF_VSOCK
CID 2, port 4052. It is independent of any DPU model. The caller is
authenticated from its kernel-reported guest CID, and the daemon derives the
only permitted target from the caller's existing `power_target` relationship.
A request never supplies a target identity or host path.

Virtual media is an opaque, whole block image. The daemon verifies and stores
the bytes, then gives QEMU the image as a read-only raw block device. It does
not partition, format, mount, label, or interpret a filesystem. A BMC adapter
that accepts individual files is responsible for constructing the complete
filesystem image before calling this API.

## Protocol

Each connection carries one request and one response. A request starts with
one newline-terminated JSON header. `create` immediately follows that header
with exactly `size_bytes` opaque bytes. Other operations have no body.
Responses are newline-terminated JSON. Protocol version 1 supports:

| Operation | Request fields | Result |
| --- | --- | --- |
| `create` | `size_bytes`, `sha256`, then the image body | Creates a detached media volume after its SHA-256 is verified. |
| `list` | none | Lists media owned by the caller's current BMC/target pair. |
| `insert` | `media_id` | Selects a detached volume as read-only attachment intent. |
| `eject` | `media_id` | Removes attachment intent without deleting the volume. |
| `destroy` | `media_id` | Deletes an ejected volume and its backing storage. |

For example, a create header is:

```json
{"version":1,"operation":"create","size_bytes":1048576,"sha256":"<64 lowercase hex characters>"}
```

A successful single-device response uses `device`; `list` uses `media`:

```json
{"version":1,"device":{"id":"<uuid>","size_bytes":1048576,"sha256":"<digest>","created_at":"<RFC3339 time>","inserted":false}}
```

The response deliberately omits the generated volume name, host storage path,
and owner UUIDs. Errors contain a safe summary in `error`; detailed structured
diagnostics remain in the daemon log.

Version 1 accepts images up to 4 GiB and gives an upload at most 30 minutes.
There is no streaming or partial-file operation. An incomplete body, checksum
mismatch, unknown operation, or malformed field fails the request and removes
the incomplete creation intent.

## Attachment and ownership behavior

A BMC/target pair can own multiple detached media volumes, but only one can be
inserted. Inserting the already-selected volume and ejecting an already-ejected
volume are idempotent. Selecting a different volume requires an eject first;
destroy requires the volume to be ejected. Media changes are rejected while a
durable target restart is in progress.

Insert and eject change desired attachment state; they do not hot-plug or
hot-unplug a running QEMU process. Any later daemon-controlled QEMU launch uses
the selected image. An in-guest reboot of the same QEMU process keeps the
device it already opened. The virtio block serial is stable for the
BMC/target pair across replacement images.

Stack reconciliation preserves BMC-managed media independently of the YAML
`volumes` list, including when a network or resource change restarts an existing
machine. Do not declare firmware media as a stack data volume. Changes to
declared data-volume identities, order, or read-only settings remain errors.

Every media volume is owned by the exact BMC/target relationship. Removing
either machine, removing `power_target`, or retargeting the relationship first
ejects and destroys all media owned by the old pair. If storage cleanup fails,
the relationship or machine removal fails instead of orphaning the media.
Startup reconciliation removes interrupted create/delete records.

`vm volume ls` reports ordinary volumes as type `data` and virtual media as
type `media`. `vm volume inspect` shows media ownership and the content digest.
The ordinary `vm volume rm` path refuses media volumes; their owning BMC must
use `destroy`.
