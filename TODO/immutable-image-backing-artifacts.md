# Immutable image backing artifacts

Status: planned

## Motivation

Each machine disk is a qcow2 overlay backed directly by the artifact path
reported by Packer. Rebuilding a tag runs Packer with `-force`, which can replace
that file in place. Existing machines still point at the same path, so their
unchanged overlays begin reading a different base image even though stack
reconciliation compares only the image tag and reports no disk replacement.
This can silently corrupt guest filesystems.

Image tags should be mutable names that select an immutable image version for
future machines. Existing machines must retain a stable reference to the exact
backing bytes from which their overlays were created.

## Scope

- Ingest every successful build artifact into immutable, state-owned storage.
- Give each ingested image version a stable UUID independent of its mutable tag.
- Persist the backing-image UUID on each machine.
- Make a tag rebuild create and publish a new version without modifying or
  deleting versions referenced by existing machines.
- Keep old versions while any machine overlay references them and reclaim them
  when unreferenced.
- Make stack comparison distinguish the configured tag from the resolved image
  version without silently rebasing existing disks.
- Migrate or safely adopt existing image registrations and machine overlays.
- Detect unexpected backing-file replacement or loss and provide actionable
  diagnostics.

## Non-goals

- Automatically rebasing or flattening existing machine overlays onto a newly
  built image.
- Automatically recreating stack machines when a tag advances.
- A remote registry, content distribution, image signing, or OCI transport.
- Cross-state-directory artifact deduplication.
- General snapshots or user-managed data volumes.
- Garbage-collecting an image version while any machine references it.

## Proposed CLI

Existing build behavior remains familiar:

```sh
vm build -t cluster/node ./images/node
vm stack up --build -f vm.yaml
```

Each invocation creates a new immutable version and moves the tag to it. Add
version visibility and inspection:

```sh
vm images inspect cluster/node
vm images versions cluster/node
vm images inspect <image-version-id>
```

Proposed concise output distinguishes the tag target from retained versions:

```text
TAG           VERSION       CREATED               REFERENCES
cluster/node  8c05a1c9...   2026-08-14T20:15:00Z  0
cluster/node  37b8de21...   2026-08-10T11:42:00Z  3
```

`vm images prune` removes only untagged, unreferenced versions. Deleting a tag
removes the name but retains its selected version while machines reference it.
Deleting a specific version is rejected while tagged or referenced.

`stack up --build` advances tags but leaves existing machine disks attached to
their original versions. A future explicit recreate workflow may opt machines
into the new version; advancing a tag alone never changes their storage.

## Proposed data model

Separate mutable tag selection from immutable artifact identity:

```go
type ImageVersion struct {
    ID              string
    ArtifactPath    string
    Format          string
    Arch            string
    CPUs            int
    MemoryMiB       int
    BootOnceNetwork bool
    SSHUser         string
    Probes          *ProbeRegistration
    SizeBytes       int64
    Digest          string
    CreatedAt       time.Time
}

type ImageTag struct {
    Name      string
    VersionID string
    UpdatedAt time.Time
}
```

Add `BackingImageID` to `Machine`. Retain `Machine.Image` temporarily as the
display/configured tag snapshot for compatibility, but never use it as the
storage reference once migration completes.

Store artifacts beneath an owned path such as:

```text
<state-dir>/images/<version-id>/disk.<format>
```

The build pipeline copies or converts Packer output to a temporary file in that
version directory, verifies format and readability, records size and a strong
content digest, fsyncs as required by the durability contract, then atomically
publishes the version and tag mapping. Published artifact files are never
modified in place.

Foreign-key or equivalent transactional checks prevent deleting a version
referenced by a machine or tag. Artifact garbage collection operates from
version UUID references, not tag strings.

## Migration and compatibility

- Existing image rows become initial image versions with their current tags.
- Existing machines are matched to the version selected by their stored tag at
  migration/adoption time.
- Before assigning `BackingImageID`, verify that the overlay's actual backing
  filename corresponds to the candidate artifact; refuse ambiguous adoption.
- Existing external artifact paths cannot become immutable merely through a
  schema change. Copy them into state-owned version directories and safely
  rebase machine overlay metadata to the copied byte-identical file, or retain
  them as explicitly legacy versions until a verified migration command runs.
- Migration must not invoke a destructive rebase or assume a missing backing
  file can be reconstructed from the current tag.

## Implementation phases

1. Add image-version/tag tables, machine backing-version references, foreign
   keys, codecs, and migration tests.
2. Implement state-owned artifact ingestion through a temporary path with
   format validation, digesting, durable publication, and cleanup.
3. Update `build`, image resolution, `create`, and `run` to use immutable
   versions and version-owned paths.
4. Update stack build and matching so tag advancement never changes an existing
   machine's backing version implicitly.
5. Add tag/version inspection, deletion, pruning, and completion behavior.
6. Implement verified adoption of legacy registrations and overlays, including
   clear diagnostics for missing or mismatched backing files.
7. Add corruption/drift detection to `inspect`, `doctor`, or a dedicated image
   verification command.
8. Run live rebuild and migration acceptance tests, document the durable model,
   update `docs/implementation-status.md`, and remove this TODO.

## Verification strategy

- Migration fixtures for empty state, unused images, multiple machines sharing
  one image, advanced tags, and missing legacy artifacts.
- Build tests proving repeated use of one tag produces distinct version UUIDs
  and distinct immutable artifact paths.
- Byte-level and digest checks showing old version files are unchanged after a
  rebuild.
- Real qcow2 backing-chain tests before and after rebuilding the selected tag.
- Live VM tests that write data, stop the VM, rebuild its image tag, restart the
  VM, and verify both guest data and base filesystem content are unchanged.
- Stack tests proving `up --build` advances tags without changing existing
  machine backing-version IDs.
- Reference-integrity tests for tag deletion, version deletion, prune, machine
  destruction, and concurrent build/run operations.
- Failure injection during copy, conversion, digest, database commit, tag
  publication, and cleanup, with no partially published version.
- Tests that deliberately alter or remove a published artifact and verify a
  precise diagnostic before machine start.
- `go test -race ./...`, `go vet ./...`, and `git diff --check`.

## Acceptance criteria

- Rebuilding a tag never modifies the backing bytes or backing path of an
  existing machine overlay.
- Every machine records the immutable image-version UUID used to create its boot
  overlay.
- New machines resolve a tag to its latest successfully published version.
- Existing machines continue to start with their original version after any
  number of tag rebuilds.
- Tagged or machine-referenced versions cannot be reclaimed.
- Untagged and unreferenced versions can be pruned without affecting any
  machine.
- A failed build or ingestion leaves the previous tag target and all existing
  versions intact.
- Legacy state is either migrated with a verified byte-identical backing chain
  or rejected with recovery guidance; it is never silently rebound.
- Stack output and image inspection make tag-versus-version identity visible.

## Risks

- Copying large artifacts into the state directory increases build time and
  storage consumption; reflink or hard-link optimizations must not compromise
  immutability.
- Hard links to mutable Packer output are unsafe because in-place writes would
  mutate the supposedly immutable version.
- Rebasing legacy qcow2 metadata is destructive if source and destination bytes
  differ, so migration must verify identity before changing metadata.
- Digest calculation adds I/O and must not expose a partially written artifact
  as published.
- Retained historical versions can consume substantial disk space without
  clear inspection and pruning UX.
- A machine-tag display snapshot can drift from the current tag target and
  confuse users unless output names both identities.

## Unresolved decisions

- Whether ingestion should always copy, use safe reflinks when available, or
  convert all formats to a canonical qcow2 base.
- Whether version IDs should be random UUIDs, content-derived IDs, or random IDs
  with a separately stored digest.
- Whether deleting a tag should automatically prune its now-unreferenced
  version or leave reclamation to `images prune`.
- Whether existing machines should continue displaying their original tag after
  that tag advances or is deleted.
- Whether legacy adoption happens automatically on database migration or
  through an explicit, resumable `vm images migrate` operation.
- Which command owns periodic artifact verification and how much digest I/O it
  performs by default.
