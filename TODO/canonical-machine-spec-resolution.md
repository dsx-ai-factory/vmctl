# Canonical machine specification and resolution

Status: planned

Priority: HIGH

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
vm create [options] <image>
vm run [options] <image>
vm stack validate
vm stack up
```

Introduce an internal input model for unresolved references and explicit
overrides, plus a `ResolvedMachineSpec` containing canonical image identity,
profile provenance, architecture, machine type, CPU model and count, memory,
firmware, NICs, egress policy, guest environment, and readiness and health
configuration. Each value that needs explanation or drift reporting records
its effective source without storing secrets.

`domain.Machine` remains the durable resource and runtime-state model. Creation
persists the accepted resolved specification, while observation remains a
separate concern.

## Implementation phases

1. Inventory every machine-setting source, current default, precedence rule,
   validator, persisted field, and drift comparison.
2. Add characterization tests that feed equivalent CLI, stack, and profile
   declarations through existing behavior and record exact diagnostics.
3. Define unresolved input and resolved specification types in a dependency-
   neutral internal package.
4. Implement one pure resolver with normalization, precedence, provenance, and
   validation; initially compare its results with existing paths in tests.
5. Move imperative machine creation to the resolver without changing output or
   persisted behavior.
6. Move stack creation and `matchesStackVM` drift checks to the same resolver.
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

- Which package should own the canonical specification without depending on
  CLI, stack, profile, or state packages?
- Which fields require durable provenance versus transient diagnostic context?
- Should absent, inherited, and explicitly selected default values remain
  distinguishable after resolution?
- How should image metadata and profile constraints report a conflict when
  neither source is an operator override?
- Which normalized specification should future stack plan and lockfile formats
  expose without freezing an internal Go structure?
