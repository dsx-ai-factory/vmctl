# Embedded stack file versioning

Status: proposed

Priority: HIGH

## Motivation

The stack parser is deliberately strict, but stack files do not identify the
grammar they target. As the format grows, the CLI needs to distinguish an
unsupported future document from an invalid current document and provide a
controlled migration path for existing files.

The current unversioned grammar is documented as
[stack file specification 0.1](../docs/stack-file-specification.md). Embedding
that version would make compatibility machine-readable.

## Scope

- Add one top-level stack format marker.
- Accept an explicit initial version while preserving existing stack files
  during a documented transition.
- Reject unsupported versions before builds, state access, environment
  resolution, or mutation.
- Include the selected format version in normalized stack output.
- Define fixtures and diagnostics for missing, supported, malformed, and
  unsupported versions.
- Migrate checked-in examples when the marker becomes required.

## Non-goals

- Versioning image metadata, probe registrations, SQLite state, `.vmi`
  artifacts, or network-pair tokens with the stack version.
- Automatically rewriting a user's stack file.
- Accepting unknown fields from a future format in an older CLI.
- Defining how long every released format remains supported; that belongs to
  the release and compatibility policy.
- Adding another version field below `images`, `networks`, or `vms`.

## Proposed CLI and data model

The proposed YAML shape adds exactly one string field named `version` at the
document root, alongside `name`, `images`, `networks`, and `vms`:

```yaml
version: "0.1"
name: lab

images:
  lab/node:
    build: ./images/node

networks:
  default:
    mtu: 1500

vms:
  node:
    image: lab/node
```

The proposed Go field belongs only on `stack.Config`:

```go
Version string `yaml:"version,omitempty"`
```

The recommended transition contract is:

1. An omitted version is interpreted as legacy format `0.1`.
2. The explicit string `"0.1"` is accepted and canonicalized as `"0.1"`.
3. Numeric `version: 0.1`, blank values, and every other string are rejected.
4. `vm stack config` always emits `version: "0.1"`, including for an accepted
   legacy unversioned input.
5. A later release may require the explicit marker only after a documented
   deprecation period and migration of all checked-in stack files.

No other field, nesting, type, default, validation rule, or meaning changes in
this proposal.

## Implementation phases

1. Approve the exact root-level string field and the unversioned transition
   contract.
2. Add parser and normalized-output support with exact diagnostic tests.
3. Add compatibility fixtures for explicit 0.1, legacy unversioned, numeric,
   blank, malformed, and unsupported versions.
4. Update the formal specification, lifecycle guide, and checked-in examples
   to carry `version: "0.1"`.
5. Exercise validation, config rendering, build, up, and down through an
   acceptance stack with the explicit marker.
6. Define the policy and tooling required before introducing format 0.2 or
   requiring an explicit version.

## Verification strategy

- Unit tests prove explicit and legacy 0.1 inputs normalize identically.
- Exact-output tests prove `stack config` emits a quoted canonical version.
- Negative tests prove numeric, blank, malformed, and unsupported versions
  fail before any client effect.
- Existing strict-field, path-resolution, environment, probe, dependency, and
  mutation tests run unchanged under explicit 0.1 fixtures.
- Example validation and one live acceptance flow prove the marker reaches the
  real CLI without changing resource behavior.

## Acceptance criteria

- A stack can explicitly declare `version: "0.1"` at the document root.
- Existing unversioned stacks follow the approved transition behavior.
- Unsupported versions fail early with the observed value, supported versions,
  and an actionable upgrade or migration hint.
- Normalized output identifies the grammar it represents.
- Parser, docs, examples, fixtures, and lifecycle behavior agree.
- The 0.1 specification describes every accepted field and compatibility rule.

## Risks

- Emitting a version for legacy input can create noisy generated-file diffs.
- Treating absence as 0.1 indefinitely weakens the value of a required marker.
- A decimal-looking version invites accidental numeric YAML and must remain a
  string in code and documentation.
- Coupling unrelated artifact versions to the stack marker would make future
  migrations unnecessarily broad.
- Claiming stable compatibility before the release policy is adopted could
  freeze immature behavior.

## Unresolved decisions

- Approve or reject the exact top-level `version: "0.1"` string shape.
- Approve or reject interpreting an absent version as legacy 0.1.
- Decide in which release, if any, an explicit marker becomes mandatory.
- Decide the minimum support window for older stack formats.
- Decide whether a future `vm stack migrate` command is necessary before 0.2.
