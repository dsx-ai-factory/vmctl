<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# State backup and restore

Status: planned

Priority: HIGH

## Motivation

SQLite state, managed image artifacts, machine overlays, identities, pairing
keys, and future volumes collectively define a lab. Users need a supported way
to preserve and verify that state before upgrades or host failure instead of
copying a live state directory by hand.

## Scope

- Create a consistent owner-only backup of durable state and selected artifacts.
- Verify manifests, sizes, digests, permissions, and schema compatibility.
- Restore into an empty state directory without overwriting unrelated data.
- Support metadata-only inspection and verification without restoration.
- Define inclusion and exclusion of machine disks, images, keys, logs, runtime
  artifacts, and future named volumes.
- Detect live mutation and running-machine consistency limitations.
- Integrate pre-migration backup guidance with release upgrades.

## Non-goals

- Crash-consistent snapshots of running guest filesystems.
- Remote backup scheduling, retention services, or deduplicated repositories.
- Adding an independent encrypted-backup format in the first version.
- Merging two arbitrary state directories in the first version.
- Preserving disposable namespaces, PIDs, sockets, TAPs, or QMP endpoints.

## Proposed CLI and data model

```sh
vm state backup --output lab.vmb
vm state backup --metadata-only --output lab-metadata.vmb
vm state verify lab.vmb
vm state restore --state-dir restored-state lab.vmb
```

The versioned archive manifest records the source VM version, state schema,
entry paths, types, modes, sizes, digests, inclusion policy, and creation time.
Archive paths are logical and cannot contain absolute or parent traversal.

## Implementation phases

1. Specify the archive envelope and inclusion policy.
2. Implement consistent SQLite snapshotting and deterministic manifest creation.
3. Add bounded streaming verification and hostile-archive rejection.
4. Restore atomically into a new state directory with permission enforcement.
5. Add machine-disk, image, pair-key, and future-volume policy options.
6. Exercise backup-before-upgrade and full disaster recovery live.

## Verification strategy

- Round trips for empty, image-only, stopped-machine, paired, and volume states.
- Concurrent-reader/writer and attempted-backup-with-running-VM tests.
- Truncation, corruption, duplicate path, traversal, symlink, oversized-entry,
  permission, and future-version fixtures.
- Restore interruption before and after publication of the target directory.
- Live boot of a restored stopped machine using only restored state.

## Acceptance criteria

- A verified backup restores an equivalent supported stopped lab into an empty
  state directory.
- Restore never partially overlays an existing state directory.
- Corrupt or incompatible input fails before publishing restored state.
- Runtime-only artifacts are excluded and reconciled after restore.
- Documentation states exactly what consistency is and is not guaranteed.

## Risks

- Large overlays and images can make backups unexpectedly expensive.
- Backing-chain or hard-link assumptions can break archive portability.
- Pairing keys and guest configuration make backup files highly sensitive.
- A metadata-consistent backup can still contain application-inconsistent disks.

## Unresolved decisions

- Whether running machines are refused, stopped automatically, or allowed only
  with an explicitly inconsistent mode.
- Whether images and machine disks default to included or require flags.
- Compression format and streaming versus random-access tradeoffs.
- Whether a later encrypted-backup envelope is needed and how its keys are
  recovered.
- Whether restore may adopt a different owner UID on another host.
