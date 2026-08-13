# Stack reconciliation and updates

Status: planned

## Motivation

The initial stack implementation safely creates, resumes, and removes owned
resources, but rejects changed definitions. Durable stack instances and an
explicit update policy are needed for interruptions, renames, and replacement.

## Scope

- Persist a stack UUID, source path, normalized digest, and owned UUIDs.
- Recover interrupted `up` and `down` operations.
- Classify metadata, restart, recreate, and destructive changes.
- Add selected-VM `up` with dependency closure.
- Define project-local versus canonical naming and rename behavior.

## Non-goals

- Continuous daemon reconciliation.
- Transactional rollback of completed external builds.
- Silent deletion of machine disks or persistent volumes.

## Proposed CLI

Add `vm stack up [-f file] [vm...] [--recreate]` and a plan preview such as
`vm stack plan`.

## Data model

Persist `StackInstance {ID, Name, Source, Digest, Phase, ResourceIDs}` and
structured owner references.

## Implementation phases

1. Add compatible state migration and stack-instance records.
2. Produce deterministic desired/current diffs and change classes.
3. Journal each mutation and recover interrupted operations.
4. Add dependency closure, recreate approval, and rename handling.

## Verification strategy

Use reordered-YAML digest fixtures, injected failures after every mutation,
cross-stack collisions, rename/recreate fixtures, and live interruption tests.

## Acceptance criteria

- Interrupted lifecycle resumes without losing ownership.
- Plans classify every change before mutation.
- Destructive changes require an explicit flag and preserve volumes.
- Selected startup includes dependencies in stable order.

## Risks

State journals can diverge from external effects; rename inference can mistake
replacement for identity preservation.

## Unresolved decisions

- A `plan` subcommand versus `up --dry-run`.
- In-place stopped-definition updates versus recreation.
- Retention of completed operation journal entries.
