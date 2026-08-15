# Structured errors and diagnostics

Status: in progress; the structured diagnostic type, centralized CLI rendering,
stack command validation, `stack ls` alias, and stack-file access/decode
vertical slice are implemented. The remaining error sites are not yet migrated.

## Motivation

The CLI currently constructs hundreds of errors and writes directly to stderr
from dozens of locations. Raw wrapping chains expose implementation operations
such as `open`, `decode`, and SQLite queries while often omitting the resource,
expected state, or corrective action that matters to an operator.

Errors are a product interface. They should say what failed, identify the
relevant resource with precise labels, and offer a safe next action without
discarding the underlying OS or third-party cause needed for classification and
debugging.

## Scope

- Use a small stable error-code taxonomy with structured summary, fields, hint,
  and wrapped cause.
- Translate filesystem, SQLite, QEMU, Packer, networking, parsing, and other
  third-party failures at their nearest semantic boundary.
- Render errors once at the CLI boundary and remove lower-level printing or
  logging of returned errors.
- Give every expected operational failure deliberate human wording and a hint
  when a concrete corrective action exists.
- Omit empty hints and raw cause chains from normal output.
- Preserve causes through `Unwrap` for `errors.Is`, `errors.As`, tests, and
  explicit future debug output.
- Preserve ambiguity candidates and other structured multi-record context
  without ad hoc printing in individual commands.
- Keep all diagnostic content free of secrets and resolved credentials.

## Non-goals

- A distinct sentinel for every OS errno, SQLite result, QMP response, or
  third-party error string.
- Logging every returned error.
- Exposing Go package names, stack traces, SQL, QMP payloads, or wrapped cause
  chains in default CLI output.
- Changing successful command output as part of the error migration.
- Localizing messages in the first implementation.
- Defining remote telemetry or automatic error reporting.

## Proposed CLI and message contract

Normal human output is:

```text
vm: <plain-language problem>
  <specific label>: <value>
  hint: <concrete corrective action>
```

The first line is one concise problem. Context uses deterministic labeled rows
such as `expected path:`, `machine:`, `current state:`, and `required state:`.
The `hint:` row is present only when nonempty. Invocation errors exit 2;
operational errors exit 1.

Approved stack-file examples are:

```text
vm: stack file not found
  expected path: /work/vm.yaml
  hint: use '-f <path>' to select a stack file
```

```text
vm: cannot read stack file
  expected path: /work/vm.yaml
  reason: permission denied
  hint: grant read access or select another file
```

```text
vm: expected a stack file
  expected path: /work/vm.yaml
  found: directory
```

```text
vm: stack file is invalid
  source: /work/vm.yaml
  location: line 18, column 7
  problem: field "memory" is not supported
```

Unknown subcommands are rejected before stack-file or runtime access. `vm stack
ls` is an alias for `vm stack ps`.

An explicit debug interface may later display the stable code, operation, and
wrapped cause chain. Its flag or environment-variable spelling remains
unresolved. Normal output never displays those implementation details.

## Data model

`internal/diagnostic.Error` contains:

- a stable `Code` classification;
- one user-facing `Summary`;
- ordered `Field {Label, Value}` context;
- an optional `Hint`;
- an unrendered wrapped `Cause`.

The initial codes are `invalid_input`, `not_found`, `conflict`,
`permission_denied`, `unavailable`, `timeout`, `corrupt`, and `internal`.
Resource-specific meaning belongs in the summary and fields rather than in a
large flat catalog of error strings. Existing domain errors may remain useful
sentinels beneath a structured diagnostic during incremental migration.

## Implementation phases

1. Add the structured diagnostic type, exact renderer tests, centralized CLI
   printing, stack subcommand validation, and stack-file vertical slice.
2. Migrate command parsing, global options, project configuration, and stack
   schema/reference/path diagnostics.
3. Migrate identifier lookup, ambiguity, ownership, lifecycle state, machine,
   image, and network conflicts.
4. Migrate image builds, artifact verification, disk/config-drive operations,
   profiles, and external executable failures.
5. Migrate QEMU/QMP, namespace networking, exports, publications, shell,
   readiness, and health-probe failures.
6. Migrate SQLite setup, migration, transaction, codec, and corrupt-state
   failures while keeping internal details out of normal output.
7. Add an explicit debug renderer, if accepted, and migrate remaining direct
   stderr writes for errors and warnings.
8. Add repository-wide enforcement, complete golden coverage, transfer the
   durable contract to docs, and remove this TODO.

Each migration phase should be a small reviewable commit with its user-facing
message table agreed before broad mechanical conversion.

## Verification strategy

- Exact-output golden tests for summaries, ordered fields, optional hints, and
  exit status.
- Cause-chain tests for `errors.Is` and `errors.As` across OS and domain errors.
- Boundary tests for not-found, permission, wrong file type, timeout,
  unavailable dependency, conflict, and corrupt-state classifications.
- Command-dispatch tests proving invalid commands perform no filesystem,
  database, network, probe, or VM runtime work.
- Redaction canaries across normal and future debug renderers.
- Inventory checks that prevent new ad hoc error printing and track unmigrated
  `errors.New`, `fmt.Errorf`, and stderr call sites without prohibiting internal
  wrapping.
- Repository verification with `go test -race ./...`, `go vet ./...`,
  `just build`, live repository-built CLI probes, and `git diff --check`.

## Acceptance criteria

- Every expected user-facing failure has a structured classification and
  deliberate message reviewed by semantic operation.
- Empty hints produce no blank or `hint:` row.
- Default output never includes a raw wrapped OS, SQLite, QEMU, Packer, or Go
  error chain.
- Original causes remain available through standard Go error inspection.
- Commands are validated before unrelated config or runtime access.
- Lower layers do not print or log errors they return.
- User-facing errors are rendered once at the command boundary with stable exit
  semantics.
- Exact-output tests cover every approved message family and verify secrets are
  absent.
- Durable user and contributor documentation replaces this plan when the
  migration is complete.

## Risks

- Overly broad codes can hide distinct remediation, while overly specific codes
  recreate the unmaintainable sentinel catalog this design avoids.
- Hiding causes without an accepted debug path can slow diagnosis of unexpected
  failures.
- Incremental migration temporarily leaves mixed old and new message styles.
- Parsing third-party error strings is brittle; adapters should prefer typed
  errors and stable exit/status data.
- Aggregate validation and rollback failures need more structure than one
  summary and may otherwise regress useful details.
- Exact message tests can become noisy if fields are not separated from copy.

## Unresolved decisions

- Whether debug output is enabled by `--debug`, an environment variable, or
  both.
- Whether structured JSON diagnostics are needed and, if so, whether codes and
  field names become a public compatibility contract.
- Whether warnings use the same diagnostic structure and renderer.
- How aggregate validation errors and primary-plus-rollback failures are
  represented without flattening multiple causes.
- Whether a lightweight analyzer should forbid direct error writes outside the
  renderer after migration.
- Whether plugin-process diagnostics share these codes or remain a separate
  protocol contract.

## Known consumers

- Every `vm` CLI command and stack workflow.
- Image builders, QEMU/QMP adapters, network namespace operations, probes, and
  the SQLite state store.
- Examples and acceptance scripts that currently match human stderr text.
- Future machine-readable automation and support/debug workflows.
