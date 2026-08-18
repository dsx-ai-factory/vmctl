# Application-layer orchestration boundaries

Status: in progress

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
- Pass typed requests to use cases and return typed results or structured
  diagnostic errors.
- Define narrow interfaces only at actual process, kernel, filesystem, registry,
  QEMU/QMP, and persistence boundaries needed by a use case.
- Preserve state transaction, rollback, diagnostic, and reconciliation
  semantics during extraction.
- Migrate incrementally by workflow, starting with canonical machine creation
  and then stack orchestration.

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
   machine resolution exists.
4. Extract machine lifecycle operations while retaining the existing
   `internal/lifecycle` service and diagnostic behavior.
5. Extract stack validate, build, up, down, and health workflows without
   breaking their ownership transaction.
6. Apply the boundary to image transfer, registry, network, pairing, and host
   workflows only where it removes orchestration from command adapters.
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
  multi-step state or runtime workflows.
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

- Whether application use cases belong in one `internal/app` package or in
  resource-oriented packages with explicit dependency rules.
- Which existing lifecycle and reconciliation services already represent the
  right application boundary and should remain unchanged?
- Should state interfaces be grouped per use case or remain concrete until an
  alternative implementation is required?
- What dependency metric should guard against orchestration returning to the
  CLI package?
