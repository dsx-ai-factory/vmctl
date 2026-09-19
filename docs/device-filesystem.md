<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Device filesystem

vmd supplies a filesystem scoped to one logical device. Every device file read
and write, including calls made by storage libraries, must use this capability.
Direct host filesystem access is outside the supported API. Native code remains
trusted and runs in QEMU's process; this contract does not claim process sandboxing.

Declare the capability in the device's **device.json**, alongside its identity
and ports:

```json
{
  "abi": 2,
  "name": "persistent-device",
  "filesystem": true,
  "ports": {
    "client": {
      "pci": {"vendor_id": 4660, "device_id": 4592, "class_id": 2176, "revision": 1},
      "bars": [4096]
    },
    "server": {
      "pci": {"vendor_id": 4660, "device_id": 4593, "class_id": 2176, "revision": 1},
      "bars": [4096]
    }
  }
}
```

This is device package metadata. Stack YAML and PCI interface fields do not
change. Omitting `filesystem`, or setting it to false, grants no filesystem.
All platform variants of a package release must agree on the declaration.

## API

The factory receives `device.VMD` separately from peer messaging:

```go
type Factory func(port string, host device.Host, peers device.Peers, vmd device.VMD) (device.Model, error)
```

`vmd.FS()` returns `(device.FileSystem, error)`. Acquiring the capability does no
file I/O. Undeclared access fails with `fs.ErrPermission`. The filesystem embeds
`io/fs.FS`, so `fs.ReadFile`, `fs.ReadDir`, `fs.Stat`, and `fs.WalkDir` work. Its
writable operations are:

| Method | Behavior |
| --- | --- |
| `OpenFile(name, flags, perm)` | Opens a file using standard `os.O_*` flags; returns `device.File`. |
| `MkdirAll(name, perm)` | Creates directories within the device namespace. |
| `Rename(old, new)` | Atomically renames an entry within the filesystem. |
| `Remove(name)` | Removes one file or empty directory. |
| `Sync(name)` | Synchronizes a file or directory, including the root `.`. |

File handles implement read, write, positional read/write, seek, truncate, stat,
sync, and close. Directory handles also support `fs.ReadDirFile`. Neither the
filesystem nor its handles expose host paths, raw descriptors, or `*os.File`.
The filesystem itself has no device-callable Close method; vmd owns its lifetime.

Names follow `fs.ValidPath`: relative, slash-separated paths, with `.` for the
root. Absolute paths and `..` components are rejected. The local provider uses
`os.Root` to prevent symbolic-link traversal outside the root. File creation
permissions may contain only `0600` bits; directory permissions only `0700` bits.
The API does not offer links, ownership changes, mmap, or arbitrary host syscalls.

## Lifetime and persistence

Storage belongs to the logical device ID in one vmd catalog. Local attachments
share its namespace, while separate devices using the same immutable library
have independent filesystems. Pairing devices across catalogs does not replicate
storage; a device's peer protocol handles any remote coordination.

vmd creates storage when it creates an opted-in device. Attachment restarts and
VM attachment removal retain it. Explicit device removal, including `vm stack
down`, removes it under the existing device lifecycle. Existing missing storage
is an error and is never silently recreated. Device upgrades retain the existing
immutable-identity rules; this feature does not add a state-preserving upgrade
or DPU replacement command.

Run filesystem operations in a worker. They may block and must not run in BAR,
reset, or interrupt callbacks. A model that starts workers must implement
`Close() error`, stop and join them there, and return terminal errors. Runtime
shutdown calls model Close before revoking the filesystem and closing remaining
file handles. Subsequent operations fail with `fs.ErrClosed`, including writes
through a previously opened handle. Closing one attachment leaves other
attachments' capabilities usable.

Write and Close do not imply durability. For a durable replacement, write a
temporary file, Sync it, Close it, Rename it over the destination, then Sync the
parent directory. Sync newly created directories and their parents as needed.
Handle every error; a failed Sync must not become a successful guest command.
Concurrent individual operations are supported, but read/modify/write sequences
are not transactions. Devices coordinate writers through their peer protocol.
vmd provides no firmware schema, database, or single-owner-port policy.

Storage libraries must use this interface too. A database driver that opens a
host filename directly needs an adapter or a different persistence format.

## Compatibility

The native C ABI remains version 2. Libraries must use the current SDK to read the expected PCI interface in
the private launch configuration. Go device sources must add the VMD
factory parameter when rebuilding with this SDK. Storage-enabled packages need
the updated vmd and SDK; their private filesystem grant is not understood by old
native runtimes. No state database migration is required.
