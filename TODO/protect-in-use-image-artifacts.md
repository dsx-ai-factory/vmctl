# Protect in-use image artifacts from deletion

Status: planned

## Motivation

Machine boot disks are qcow2 overlays whose backing file is the registered
image artifact. `vm images delete` currently removes an image registration and
then deletes that artifact without checking whether any machine still uses the
image tag. A stopped or running machine can therefore remain in durable state
with an overlay whose backing file no longer exists.

`images prune` already preserves image tags referenced by machines. Explicit
deletion needs at least the same integrity guarantee, including protection
against a concurrent `create` or `run` that is between image resolution and
machine registration.

## Scope

- Refuse explicit deletion while any machine references the selected image.
- Report the blocking machines by stable name and ID.
- Apply the rule to stopped, running, and frozen machines because all retain the
  same backing-file dependency.
- Coordinate image deletion with machine overlay creation so deletion cannot
  race the resolve/clone/register sequence.
- Preserve safe bulk-delete behavior when one requested image is in use.
- Keep `images prune` and explicit deletion consistent about what counts as an
  image reference.
- Add focused store, CLI, concurrency, and backing-file integrity tests.

## Non-goals

- Flattening or rebasing an existing machine overlay to make an image
  deletable.
- Adding a force option that knowingly leaves broken machine disks.
- Versioning rebuilt image tags or ingesting build output into immutable
  state-owned storage; that is tracked separately.
- Changing machine destruction or stack ownership behavior.
- Making bulk deletion transactionally all-or-nothing across every requested
  image.

## Proposed CLI

Keep the existing commands:

```sh
vm images delete <image> [image...]
vm images rm <image> [image...]
vm images prune
```

Deleting a referenced image fails without changing its registration or
artifact:

```text
vm: image "cluster/node" is in use by 2 machines
  2d44...  control-plane
  79a1...  worker-1
```

No `--force` escape hatch is proposed. A user must first destroy the dependent
machines or, in future, explicitly flatten/rebase them through a storage
operation that preserves their data.

For multiple targets, retain the current left-to-right processing contract.
Images successfully deleted before a later blocked target remain deleted, and
the command must print only IDs actually removed. Document this partial-success
behavior in command help.

## Proposed data model

No durable schema change is required for the initial implementation. Existing
`Machine.Image` values identify persisted references to the current image tag.
Add a store error and structured reference detail, for example:

```go
var ErrImageInUse = errors.New("image is in use")

type ImageInUseError struct {
    Image    domain.Image
    Machines []identifier.Candidate
}
```

Use a per-image advisory lock under the selected state directory to close the
cross-process race between overlay creation and deletion. Machine creation
holds a shared lock from image resolution through successful overlay creation
and machine registration. Image deletion holds the exclusive lock while it
rechecks durable references, removes the registration, and removes or safely
rolls back the artifact operation. Lock file names derive from image UUIDs, not
user-controlled tags, and lock files are disposable coordination state.

When immutable image versions are implemented, the reference check must move
from tags to stable backing-image UUIDs without weakening this contract.

## Implementation phases

1. Add `ErrImageInUse`, reference discovery, and an atomic store operation that
   refuses removal when persisted machines use the selected image tag.
2. Add per-image advisory locking shared by `create`, `run`, explicit deletion,
   and any other path that creates a backing overlay.
3. Make CLI errors list all blocking machines and clarify partial success for
   multi-image deletion.
4. Consolidate prune and delete reference classification so they cannot drift.
5. Add regression, concurrent-process, and real `qemu-img` backing-chain tests.
6. Document the deletion contract, record verification in
   `docs/implementation-status.md`, and remove this TODO after acceptance.

## Verification strategy

- Store tests that reject deletion for stopped, running, and frozen machines.
- CLI tests proving a rejected deletion leaves both the image row and artifact
  untouched and prints every blocker.
- Tests with multiple machines sharing one image and machines using unrelated
  images.
- Bulk-delete tests covering a blocked target before, between, and after
  deletable targets.
- Concurrent tests that pause overlay creation after image resolution while a
  second process attempts deletion; deletion must wait and then observe the new
  machine reference.
- Crash/error injection around lock acquisition, overlay creation, machine
  insertion, registration removal, and artifact removal.
- A real `qemu-img info --backing-chain` test showing every surviving machine
  overlay retains an existing backing file after delete and prune operations.
- `go test -race ./...`, `go vet ./...`, and `git diff --check`.

## Acceptance criteria

- `vm images delete` and `rm` cannot remove an image registration or artifact
  referenced by any persisted machine.
- The refusal identifies every blocking machine using stable names and IDs.
- Stopped machines receive the same protection as running machines.
- A concurrent machine creation cannot produce a registered overlay whose
  backing artifact was deleted during creation.
- Deleting an unreferenced image still removes its registration and artifact.
- `images prune` uses the same reference definition and retains all referenced
  artifacts.
- All failure paths leave enough state to retry deletion safely.

## Risks

- Tag-based references are ambiguous across a tag rebuild; this plan provides
  immediate protection but must later migrate to immutable image UUIDs.
- Advisory locks protect only cooperating `vm` processes and cannot prevent a
  user from manually deleting or replacing a Packer artifact.
- Filesystem deletion and SQLite mutation are not one atomic operation, so
  failure ordering and rollback need explicit tests.
- Long-running or wedged `qemu-img` operations can delay deletion while holding
  a shared lock.

## Unresolved decisions

- Whether bulk deletion should keep current partial-success semantics or first
  preflight every target and become all-or-nothing.
- Whether advisory locks should be a reusable state-wide artifact-lock API or
  remain image-specific until other managed storage exists.
- Whether artifact removal should precede registration removal with rollback,
  or use a durable deleting state that reconciliation can finish after a crash.

