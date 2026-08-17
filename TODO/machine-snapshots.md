# Machine and volume snapshots

Status: planned; depends on stable named-volume ownership from
`TODO/storage-and-bind-mounts.md`

## Motivation

PXE installation, upgrade testing, controller recovery, and fault injection
benefit from fast return to a known disk state. Independent snapshots should
be explicit durable objects with clear consistency and storage ownership rather
than ad hoc qcow2 operations.

## Scope

- Create, list, inspect, restore, and delete stopped-machine snapshots.
- Snapshot the boot overlay and selected attached managed volumes.
- Preserve stable machine identity while making restore effects explicit.
- Record parent image and volume identities, disk digests, and creation time.
- Protect snapshots from deletion while dependent snapshots or clones exist.
- Integrate snapshot effects with stack drift and planning.
- Define future online quiescing without claiming it in the first version.

## Non-goals

- Live snapshots in the first implementation.
- Crash-consistent atomic snapshots across multiple running disks.
- Guest filesystem quiescing without an explicit supported agent contract.
- Hypervisor memory snapshots or migration.
- Deduplicated remote snapshot storage.

## Proposed CLI and data model

```sh
vm snapshot create node1 before-upgrade
vm snapshot list node1
vm snapshot inspect node1/before-upgrade
vm snapshot restore node1/before-upgrade
vm snapshot delete node1/before-upgrade
```

`Snapshot` records UUID, machine UUID, name, creation time, source boot ID,
parent image identity, member disk/volume identities, immutable artifact paths,
sizes, digests, and consistency mode. Restore is a journaled destructive
operation requiring the machine to be stopped.

## Implementation phases

1. Complete named-volume identity and QEMU block-node foundations.
2. Specify snapshot ownership, backing-chain, and deletion invariants.
3. Add stopped boot-disk snapshot creation and verification.
4. Add selected managed-volume members and journaled restore.
5. Integrate dependency checks, stack planning, clone behavior, and pruning.
6. Run PXE-install and failed-upgrade restore acceptance.

## Verification strategy

- Snapshot/restore round trips with disk-content sentinels.
- Backing corruption, missing member, interrupted create/restore, dependency,
  deletion-order, and concurrent-operation tests.
- Exact QEMU/qemu-img boundary tests through the repository interfaces.
- Live boot before mutation, after mutation, and after restore.
- Multi-volume refusal tests until an accepted consistency mode exists.

## Acceptance criteria

- A stopped machine can return to a verified prior boot-disk state.
- Restore refuses incompatible, corrupt, incomplete, or in-use snapshots before
  replacing current storage.
- Snapshot and current disk ownership remain unambiguous after interruption.
- Stack planning reports restore-induced drift without silently recreating disks.
- Documentation states that stopped-disk consistency is not guest application
  consistency.

## Risks

- Qcow2 backing chains can become deep, fragile, or difficult to reclaim.
- Restore is destructive and can discard valuable current state.
- Multi-disk snapshots can appear atomic when they are not.
- Image deletion, clone, and volume retention rules can create dependency cycles.

## Unresolved decisions

- External versus internal qcow2 snapshots.
- Whether restore first preserves the current state as an automatic snapshot.
- Maximum chain depth and flattening policy.
- Whether stack-owned snapshots survive `stack down`.
- How future guest-agent quiescing is declared and verified.
