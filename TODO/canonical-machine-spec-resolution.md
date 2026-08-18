# Canonical machine specification and resolution

Status: in progress; phases 1 through 6 complete, phase 7 pending

Priority: HIGH

The current source, precedence, validation, persistence, and drift inventory is
now durable in [docs/machine-specification.md](../docs/machine-specification.md).
`internal/machinespec` owns the pure canonical resolver and source provenance,
and imperative and stack creation persist its resolved result. Stack creation
now resolves directly instead of reconstructing `run` arguments, and stack
drift compares the same canonical desired fields with durable machine state.
Superseded helpers and live acceptance remain pending.

## Motivation

Imperative machine commands, stack YAML, project configuration, image metadata,
and VM profiles all contribute values to a machine definition. Today those
inputs are resolved and compared along more than one code path, especially in
`internal/cli/machine.go` and `internal/cli/stack.go`. That makes precedence,
validation, persistence, and drift behavior harder to change safely because a
new machine option can require parallel implementations.

VM should retain every supported input surface while resolving all of them to
one canonical, fully validated machine specification before state or runtime
mutation begins.

## Scope

- Define one internal resolved-machine specification shared by imperative,
  stack, and profile-backed workflows.
- Define explicit precedence for platform, project, image, suite, profile,
  stack, and command-line values.
- Centralize default application, normalization, cross-field validation, and
  source-aware conflict diagnostics.
- Preserve enough provenance to explain effective values and compare declared
  intent with persisted state.
- Use the canonical specification for machine creation, stack matching, drift
  detection, and future planning or lockfile work.
- Keep persisted runtime and observed state separate from desired input.

## Non-goals

- Removing project configuration, stack YAML, profiles, image defaults, or CLI
  flags.
- Changing documented precedence or accepted configuration as an incidental
  consequence of the refactor.
- Making the canonical specification a public Go API or a direct SQLite row.
- Combining desired configuration with QEMU process or probe observations.
- Adding inheritance, mixins, implicit image builds, or new configuration
  syntax.

## Proposed CLI and data model

Existing commands and configuration remain valid and retain their current
output:

```text
vm create --name <name> [--image <image>] [options]
vm run --name <name> [options] [image]
vm stack validate
vm stack up
```

Introduce an internal input model for canonical image, profile, and attachment
references plus explicit override layers, and a `ResolvedMachineSpec`
containing canonical image identity, profile provenance, architecture, machine
type, CPU model and count, memory, firmware, NICs, egress policy, guest
environment, and readiness and health configuration. Reference lookup remains
at the application boundary so resolution itself stays pure. Each value that
needs explanation or drift reporting records its effective source without
storing secrets.

`domain.Machine` remains the durable resource and runtime-state model. Creation
persists the accepted resolved specification, while observation remains a
separate concern.

## Implementation phases

1. Completed 2026-08-17: inventory every machine-setting source, current
   default, precedence rule, validator, persisted field, and drift comparison.
2. Completed 2026-08-17: add characterization tests that feed equivalent CLI,
   stack, and profile declarations through existing behavior and record exact
   diagnostics.
3. Completed 2026-08-17: define source-layer input and resolved specification
   types in the dependency-neutral `internal/machinespec` package.
4. Completed 2026-08-17: implement one pure resolver with normalization,
   precedence, secret-safe provenance, copying, and cross-field validation.
5. Completed 2026-08-17: move imperative machine creation to the resolver
   without changing output or persisted behavior.
6. Completed 2026-08-17: move stack creation and persisted-state drift checks
   to direct canonical resolution, removing reconstructed `run` arguments and
   hidden stack-to-command handoff fields.
7. Remove superseded resolution and validation helpers after parity and live
   acceptance are demonstrated.

## Verification strategy

- Table-driven precedence tests for every source and meaningful combination.
- Equivalence tests proving CLI and stack inputs produce the same resolved
  specification when they express the same machine.
- Exact structured-diagnostic tests for invalid and conflicting values.
- Golden persistence and drift tests covering profiles, multiple NICs, guest
  environment, readiness, health, firmware, and architecture.
- Existing imperative and checked-in stack acceptance through
  `build/bin/vm --state-dir .state`.
- Run `go test -race ./...`, `go vet ./...`, `just build`, and
  `git diff --check` before acceptance.

## Acceptance criteria

- Imperative and declarative machine workflows call the same resolver.
- Every effective machine field has one authoritative precedence and
  validation implementation.
- Stack drift compares canonical desired intent with persisted resolved state
  instead of independently reimplementing resolution.
- Existing supported machine, stack, project, image, and profile inputs retain
  behavior and diagnostics or have explicitly reviewed compatibility notes.
- Adding a machine option does not require separate defaulting and validation
  implementations for CLI and stack workflows.

## Risks

- An incomplete input inventory could silently change precedence or defaults.
- Recording provenance can accidentally retain protected input values.
- Reusing a persistence-oriented type as desired state could preserve the
  current coupling under a new name.
- A large one-step conversion would make parity failures difficult to isolate.

## Unresolved decisions

- Should explicitly selecting the same built-in profile used by the platform
  default become distinguishable from accepting that default? The current flag
  adapter cannot distinguish those cases and records the effective built-in as
  platform-selected.
- How should image metadata and profile constraints report a conflict when
  neither source is an operator override?
- Which normalized specification should future stack plan and lockfile formats
  expose without freezing an internal Go structure?

## Decisions recorded during phases 1 through 5

- `internal/machinespec` owns the canonical input, resolved value, precedence,
  provenance, and cross-field validation without depending on CLI, stack,
  profile resolution, lifecycle, or state packages.
- Provenance is transient. It records effective field sources and environment
  variable names, never guest environment values.
- The resolved specification is secret-bearing application input and remains
  separate from the secret-free creation plan.
- `domain.Machine` remains the durable registration and observed runtime model;
  one CLI adapter maps the resolved desired specification into it.
- Stack drift now compares every canonical persisted desired field. This is
  intentionally stricter than the former checks: inherited resource values,
  backing-image identity, generated NIC identity, hardware defaults, and
  effective probe state can now report drift even when the stack omitted an
  explicit override.
