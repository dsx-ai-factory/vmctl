# Application-layer orchestration boundaries

Status: in progress; machine creation, clone, lifecycle, publication, and
destruction, whole-stack orchestration, network creation/destruction/export and
observation, network pairing and pair observation, image build, local and
registry transfer, image deletion and pruning, registry credentials, and host
setup/readiness now use resource-oriented service boundaries; profile catalog
observation, reusable profile/image selection, and embedded build-context
staging also live outside the CLI

Priority: HIGH

## Motivation

`internal/cli` currently owns argument parsing and output, but it also performs
resource lookup, dependency resolution, state transactions, runtime mutation,
rollback, and reconciliation. The package therefore depends on much of the
repository, and useful workflows are difficult to exercise without constructing
a CLI object.

VM should keep its single binary and full feature set while separating command
adaptation from reusable application workflows. The goal is clearer ownership
and testing, not more layers for their own sake.

## Scope

- Introduce application use cases for orchestration currently embedded in CLI
  command methods.
- Keep flag parsing, help, text or structured rendering, and exit-code mapping
  at the command boundary.
- Keep resource lookup, validation, filesystem preparation, state/runtime
  mutation, compensation, and reconciliation out of command adapters. The CLI
  boundary is a protocol adapter, not an application-workflow owner.
- Pass typed requests to use cases and return typed results or structured
  diagnostic errors.
- Define narrow interfaces only at actual process, kernel, filesystem, registry,
  QEMU/QMP, and persistence boundaries needed by a use case.
- Preserve state transaction, rollback, diagnostic, and reconciliation
  semantics during extraction.
- Continue migrating incrementally by workflow. Machine and stack orchestration
  establish the current pattern; remaining extraction should target image,
  registry, host, and observation workflows only where it removes coordination
  from command adapters.

## Non-goals

- Removing commands or supported workflows.
- Adding a daemon, service process, REST API, plugin system, or public Go SDK.
- Creating one application interface for every domain type or package.
- Replacing concrete domain values with mocks throughout the implementation.
- Splitting the repository or binary merely to reduce package size.
- Rewriting all CLI command families in one change.

## Proposed CLI and data model

The public CLI remains unchanged. A command adapter parses arguments into a
typed request, invokes one use case, and renders its result exactly once:

```text
CLI parse -> application use case -> domain/state/runtime boundaries
          <- typed result or diagnostic error <-
```

Application services live with the resource-oriented package that owns their
invariants; there is no universal application service or lifecycle executor.
Domain objects remain passive data. Services expose a consistent
resolve/validate/plan/apply vocabulary plus resource-specific methods such as
machine clone and network export.

Application request types contain already parsed operator intent, not flag-set
objects or writers. Result types contain resource identities and presentation-
neutral facts, not formatted tables. The canonical resolved machine
specification is shared with `TODO/canonical-machine-spec-resolution.md` rather
than duplicated in application requests.

Interfaces are declared by the consuming application package and remain narrow.
Internal domain logic uses concrete values unless a real replaceable system
boundary exists.

## Implementation phases

1. Record the current dependency graph and identify command methods that mix
   parsing, orchestration, and rendering.
2. Define boundary rules and a small package layout in
   `docs/code-organization.md` before moving code.
3. Extract machine create/run as the first typed use case after canonical
   machine resolution exists. Completed.
4. Extract machine lifecycle, clone, publication, and destruction operations
   through `MachineService` while retaining diagnostic behavior. Completed.
5. Extract stack validate, build, up, down, and health workflows without
   breaking their ownership transaction. The typed stack plan and apply
   boundary are complete; independent build and observation extraction remains
   conditional on demonstrating a simpler boundary.
6. Apply the boundary to image transfer, registry, network, pairing, and host
   workflows only where it removes orchestration from command adapters.
   Network lifecycle/export/pairing, image build/publication, local image
   import/export, image deletion/pruning, and profile build-context staging are
   complete; OCI registry push/pull now use a typed transfer service that
   composes the shared image artifact boundary, and registry login/logout use a
   credential service with bounded secret input. Host dependency/setup workflows
   already use `SetupManager`, and host readiness now uses a typed inspection
   service that owns readiness classification and diagnostics. Network list,
   inspect, and reconcile now use a typed observation service that owns runtime
   reconciliation, default-network materialization, catalog/export joins,
   observation timeouts, and diagnostics. Profile list/inspect and the shared
   profile/image selection used by machine and stack planning now use a typed
   catalog service. Pair list, inspect, and reconcile now use `PairingService`
   for saved-state lookup, bounded observation, and post-apply status. Remaining
   machine and stack observation workflows are candidates.
7. Remove obsolete CLI helpers and update durable organization guidance.

## Verification strategy

- Characterization tests for exact CLI output, diagnostics, and exit codes
  before each extraction.
- Direct use-case tests using narrow fakes at external boundaries.
- Tests proving command parsing and rendering do not perform state or runtime
  mutation outside the invoked use case.
- Failure injection around transaction, process, network, and QEMU boundaries
  to preserve rollback and wrapped causes.
- Existing orchestration and live-acceptance workflows through the repository-
  built CLI.
- Track package dependency direction and reject cycles in repository tests.

## Acceptance criteria

- CLI command adapters parse, invoke, and render; they do not coordinate
  resource resolution, validation, filesystem, state, or runtime workflows.
- Machine and stack workflows can be tested directly without constructing flag
  sets or capturing CLI writers.
- Structured diagnostic errors are still classified at semantic boundaries and
  rendered once by the CLI.
- The CLI package's dependency fan-out is materially lower without increasing
  interface count across ordinary domain code.
- All existing commands and supported feature workflows remain available.

## Risks

- A generic application service can become a new god object with a different
  package name.
- Interfaces introduced before use-case boundaries are understood can obscure
  behavior and increase test-only abstractions.
- Moving orchestration can accidentally move error rendering below the command
  boundary.
- Parallel old and new paths can diverge if migration remains incomplete for
  too long.

## Unresolved decisions

- Should state interfaces be grouped per use case or remain concrete until an
  alternative implementation is required?
- What dependency metric should guard against orchestration returning to the
  CLI package?
