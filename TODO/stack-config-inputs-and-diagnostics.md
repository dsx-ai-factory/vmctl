# Stack configuration inputs and diagnostics

Status: in progress

Priority: HIGH

Progress: structured literal and `valueFrom.env` VM environment inputs are
implemented. Source-aware aggregate diagnostics and portable path handling
remain planned.

## Motivation

Strict literal YAML is predictable, but a validation failure should identify
the source file, field, and offending value without forcing the operator to
fix one error per invocation. Stack files also need portable path text for
display and reproducibility while runtime operations use canonical paths.

## Scope

- Retain YAML source spans through parsing and normalization.
- Report independent schema, reference, and path failures together when doing
  so does not obscure dependency errors.
- Validate build and bind paths, symlinks, expected file types, and allowed
  path boundaries before mutation.
- Retain explicit literal `value` and process `valueFrom.env` inputs.
- Resolve every `valueFrom.env` input before image builds, network creation,
  config-drive creation, or other stack mutation.
- Preserve portable path text separately from canonical runtime paths.

## Non-goals

- Docker Compose interpolation compatibility.
- Executing shell expressions from YAML.
- Treating `value` or `valueFrom.env` as protected storage. Both remain
  ordinary plaintext machine configuration and must be documented as such.
- Adding a credential store or another configuration-value source.
- Weakening strict unknown-field, duplicate-key, or reference validation.

## Proposed CLI and data model

The existing commands and stack schema remain unchanged:

```text
vm stack validate [path]
vm stack config [path]
vm stack build [path]
vm stack up [path]
```

Parsed stack values retain an internal source location containing file, line,
and column. Path-bearing values retain both their portable spelling and a
canonical path resolved against the declaring file. Source metadata is
diagnostic-only and is not persisted as machine or network state.

`stack validate` and `stack config` do not read process-environment values.
Mutation commands resolve all required `valueFrom.env` entries as one
preflight step and fail before the first effect if any are missing or invalid.

## Implementation phases

1. Retain source locations for stack mapping keys and scalar values.
2. Define deterministic ordering and grouping for independent diagnostics.
3. Add canonical path resolution with portable source text retained for
   normalized output.
4. Validate build contexts, bind sources, symlinks, and file types before
   planning mutations.
5. Consolidate environment resolution into a single pre-mutation batch.
6. Document the accepted input, path, and plaintext-environment contracts.

## Verification strategy

- Golden tests for exact file, line, column, field, and value context.
- Multi-error tests proving independent failures are aggregated in stable
  source order while dependent errors are suppressed.
- Path tests covering relative paths, nested stack files, symlinks, missing
  files, wrong file types, and attempts to escape allowed boundaries.
- Tests proving validation and normalized output do not require environment
  values, while mutation resolves every required value before any effect.
- Regression tests proving diagnostic rendering never includes unrelated
  process-environment values.
- Run `go test -race ./...`, `go vet ./...`, stack validation, and `just build`.

## Acceptance criteria

- Stack errors identify the declaring source location and precise field.
- Independent validation failures are reported together in deterministic
  order.
- Invalid paths and missing environment inputs fail before builds or state and
  runtime mutation.
- Normalized configuration preserves portable path intent rather than leaking
  workstation-specific canonical paths.
- Documentation clearly states that machine environment values are persisted
  and delivered to the guest as plaintext configuration.

## Risks

- Retaining source nodes alongside normalized values can duplicate parsing
  state and complicate otherwise simple configuration types.
- Over-aggregation can bury the primary failure under derivative errors.
- Canonicalization behavior can vary across platforms and filesystem races can
  invalidate a preflight result before later use.
- Environment values can leak if a diagnostic accidentally renders resolved
  machine configuration rather than field metadata.

## Unresolved decisions

- Whether normalized output should preserve the exact original path spelling
  or a cleaned path relative to the declaring stack file.
- Which errors are independent enough to aggregate without producing noise.
- Whether include/import support, if ever added, should preserve a source stack
  or flatten all diagnostics into the root invocation.
