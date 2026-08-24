<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# CLI and application service boundary

Status: in progress

Priority: HIGH

## Motivation

`internal/cli` currently owns command syntax and rendering, but it also opens
state, constructs live dependencies and resource services, resolves durable
resources, applies semantic defaults, creates identities and timestamps, and
coordinates some cross-resource workflows. That makes the CLI an application
service locator rather than a presentation adapter. It also means another Go
caller would have to reproduce CLI behavior to create or operate the same
resources correctly.

Establish one typed application boundary shared by the foreground CLI, daemon
workers, tests, and a possible future Go SDK. The CLI should translate command
syntax into typed application requests and render typed responses. Application
services should own semantic validation, resource resolution, defaults,
mutation ordering, compensation, and observation.

## Scope

- Add a per-invocation application scope containing explicit resolved values
  such as the state directory and caller working directory.
- Add a named function type that opens one application runtime for that scope.
- Compose the state store and named machine, image, network, stack, pairing,
  and related services inside the runtime rather than inside `internal/cli`.
- Represent service operations with named request, response, and function
  types shaped as `Operation(context.Context, Request) (Response, error)`.
- Keep absent function capabilities representable as `nil`; stateful CLI
  commands must report a structured unavailable error instead of panicking.
- Move user-intent resolution and business behavior out of CLI handlers one
  vertical slice at a time, beginning with machine creation.
- Keep command parsing, input-file acquisition, confirmation prompts,
  rendering, stream selection, and exit-status mapping in the CLI adapter.
- Preserve the existing CLI, daemon routing, diagnostics, persisted state,
  recovery, and compatibility contracts throughout the migration.

## Non-goals

- Changing public command names, options, output, or exit-code classes.
- Changing the stack YAML schema or any persisted SQLite shape.
- Publishing or committing to a stable public Go SDK in the first delivery.
- Introducing a generic service interface, reflection-based dispatcher,
  dependency-injection framework, or untyped request envelope.
- Moving human, table, or CLI JSON rendering into application services.
- Replacing the existing resource services, action boundaries, recovery
  semantics, or narrow third-party adapters with a parallel implementation.
- Forcing interactive console, log-follow, SSH, or daemon-serving operations
  into buffered response values when a typed stream or session is appropriate.

## Proposed CLI and data model

This work adds no public CLI or durable data model. The internal application
entry point has this shape:

```go
type Scope struct {
	StateDir   string
	WorkingDir string
}

type RuntimeFactory func(
	context.Context,
	Scope,
) (Runtime, error)

type Runtime struct {
	Machines MachineService
	Images   ImageService
	Networks NetworkService
	Stacks   StackService
	Pairing  PairingService
	Close    func() error
}
```

`RuntimeFactory` is a defined function type, not a single-method interface or
function alias. A live constructor returns a closure over process-level
dependencies such as QEMU, Packer, network clients, clocks, and identity
generation. Opening the factory resolves scope-specific state and returns
services that share the resulting store and runtime dependencies. The CLI
receives the factory through construction; `internal/app` never imports
`internal/cli`.

Application capabilities use named functions grouped by resource:

```go
type CreateMachine func(
	context.Context,
	CreateMachineRequest,
) (CreateMachineResponse, error)

type MachineService struct {
	Create CreateMachine
}

type CreateMachineRequest struct {
	Name          string
	Image         string
	Architecture  string
	CPUs          *int
	MemoryMiB     *int
	AllowEgress   bool
	Networks      []MachineNetworkRequest
	ProbeOverride *ProbeOverride
}

type CreateMachineResponse struct {
	Machine Machine
}
```

Request types describe user intent rather than accepting a preassembled
durable domain object. Optional scalar values must distinguish omission from
an explicit zero where that distinction affects defaulting or validation.
Services return enough typed information to render every supported format
without a second state lookup. CLI-specific view types preserve the CLI output
contract independently from any later public SDK representation.

`context.Context` remains reserved for cancellation, deadlines, and
request-scoped tracing. State paths, working directories, environment-derived
configuration, and service dependencies are explicit typed inputs and are not
stored in context values.

The executable composition direction is:

```text
cmd/vm
  |-- constructs the live app.RuntimeFactory
  `-- injects it into cli.Runner

cli --> app request/response contracts
app -/-> cli
```

## Implementation phases

1. Define `Scope`, `RuntimeFactory`, `Runtime`, named machine operation types,
   and live runtime composition outside `internal/cli`.
2. Make each CLI invocation resolve one scope and lazily open at most one
   runtime for commands requiring durable state; stateless commands continue
   without a factory.
3. Move machine-create identity generation, image and network resolution,
   attachment normalization, probe/spec resolution, reconciliation, defaults,
   deadlines, and lifecycle invocation behind `MachineService.Create`.
4. Convert the machine-create CLI handler to syntax conversion and response
   rendering, retaining exact diagnostics and output.
5. Move remaining imperative machine operations behind the application
   machine service, using typed stream or session responses where necessary.
6. Add image, network, pairing, host, and daemon application capabilities and
   remove their live service construction from CLI handlers.
7. Move stack runtime composition out of `internal/cli`; stack orchestration
   must call machine and network capabilities directly without a `*cli.CLI`
   callback.
8. Make foreground and daemon execution construct the same scoped runtime,
   then remove the mutable CLI service-locator fields and legacy constructors.
9. Record the lasting application-boundary and verification contracts under
   `docs/`, decide whether to expose or extract a public Go SDK, and remove this
   TODO when the migration is accepted.

## Current progress

- Phases 1 through 4 are complete for the machine-create vertical slice.
- `cmd/vm` injects the live named runtime factory; stateful CLI invocations
  resolve an explicit scope and close the resulting runtime, while stateless
  commands do not open it.
- Machine-create user intent, reconciliation, identity and time generation,
  image and network resolution, NIC normalization, machine-spec resolution,
  and lifecycle mutation now live in `internal/app`.
- Machine list, clone, start, stop, restart, kill, freeze, unfreeze, and
  multi-target destruction now use named application capabilities. The
  application layer owns reconciliation, deadlines, mutation requests, and
  partial-success response data for those operations.
- Direct application tests and CLI adapter tests cover typed invocation, scope
  isolation, lazy opening, nil factory behavior, response rendering, and
  runtime closure.
- Remaining CLI resources continue to use the transitional store and legacy
  dependency fields until their named application capabilities are migrated.

## Verification strategy

- Preserve exact CLI output, structured diagnostics, and exit statuses with
  existing command tests before removing a legacy path.
- Add direct application-service tests proving CLI-independent defaulting,
  semantic validation, resource resolution, mutation, and response values.
- Add factory tests for scope isolation, one-store-per-runtime ownership,
  close failures, nil capabilities, and two independent state directories.
- Prove machine creation through both the CLI adapter and direct typed service
  call produces equivalent durable state and external typed action traces.
- Continue using real temporary SQLite stores and narrow dry external clients;
  do not replace application algorithms with broad mocks.
- Prove stateless help, version, and completion paths do not open a runtime.
- Prove stateful commands fail deterministically when the runtime factory or
  required capability is absent.
- Run focused package tests during each slice, followed by `just check-ci` for
  every completed migration phase.

## Acceptance criteria

- CLI handlers contain only syntax validation/conversion, input acquisition,
  confirmation, application invocation, and presentation behavior.
- Application requests can express the same intent without importing the CLI
  package or urfave types.
- Every stateful invocation uses one explicit scope and at most one application
  runtime whose closure error is handled at the command boundary.
- Machine creation through the application service owns all semantic defaults,
  resource resolution, canonical specification construction, and mutation.
- Stack orchestration no longer depends on or calls through `*cli.CLI`.
- Live dependency composition is outside `internal/cli`, and tests can inject
  named function capabilities without implementing thin client interfaces.
- Existing CLI, daemon, state, diagnostic, recovery, and output compatibility
  tests remain green.
- The accepted boundary is documented durably before this TODO is removed.

## Risks

- A broad runtime can become another service locator unless each operation has
  a narrow typed request and capability and services compose each other only
  for explicit workflows.
- Moving only constructors while leaving resolution and defaults in CLI would
  preserve the business-logic duplication that this design is meant to remove.
- Returning internal persistence objects directly could accidentally turn
  storage representation into a future SDK compatibility contract.
- Directly JSON-marshalling application responses could couple SDK evolution
  to the stable CLI machine-readable output contract.
- Making every operation buffered would mishandle interactive and long-lived
  streams; those operations need explicit typed streaming responses.
- Per-invocation runtime ownership must remain efficient in the daemon and
  must not weaken state-directory locking or operation claims.
- An incremental migration temporarily leaves two construction paths; tests
  must reject semantic divergence before each legacy path is removed.

## Unresolved decisions

- Whether the application contracts settle in `internal/app`, the module-root
  `vm` package, or a separately versioned SDK after the internal migration.
- Whether response DTOs should initially wrap domain snapshots or use distinct
  application representations before any public SDK commitment.
- Which operation follows machine creation as the next vertical slice:
  imperative machine lifecycle or stack orchestration.
- Whether progress and recoverable warnings use a runtime-scoped typed event
  sink or operation-specific streaming responses.
- Which invocation-derived values beyond state directory and working directory
  belong in `Scope` rather than explicit operation requests.
