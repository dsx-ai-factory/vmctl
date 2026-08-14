# Stack configuration inputs and diagnostics

Status: planned

## Motivation

Strict literal YAML is predictable, but larger stacks need protected inputs
and source-aware multi-error diagnostics.

## Scope

- Report source spans and aggregate independent validation errors.
- Validate build/bind paths, symlinks, and allowed path boundaries.
- Add explicit allow-listed environment or input-file values.
- Add protected secret references and redact normalized output.
- Preserve portable path text separately from resolved paths.

## Non-goals

- Docker Compose interpolation compatibility.
- Plaintext secrets in canonical state or normalized output.
- Executing shell expressions from YAML.

## Proposed CLI

Extend `validate` and `config` with `--env-file` or `--set NAME=value` after a
syntax is selected.

## Data model

Plans retain `SourceSpan`, portable paths, resolved paths, and opaque
`SecretReference` values.

## Implementation phases

1. Retain YAML nodes and attach source spans.
2. Add aggregate schema/reference/path diagnostics.
3. Define explicit input grammar and missing-input errors.
4. Add secret providers and end-to-end redaction.

## Verification strategy

Use golden multi-error messages, moved-directory fixtures, symlink escape
tests, missing-input cases, and secret-leak assertions for stdout and state.

## Acceptance criteria

- Validation reports independent errors with locations.
- Path security and symlink behavior are documented and enforced.
- Missing inputs fail before mutation.
- Config output and state never reveal secret values.
- A large stack can identify the exact VM, NIC, BMC binding, network, build, or
  readiness dependency responsible for a failed plan or launch.

## Risks

Scalar coercion can obscure intent; diagnostics may echo secrets; strict path
policy may reduce portability.

## Unresolved decisions

- Input allow-list syntax and precedence.
- Initial secret provider and file permissions.
- Whether aliases remain permanently prohibited.

## Known consumers

- `TODO/nico-e2e-lab.md` needs protected registry, BMC, Vault, Keycloak, and
  bootstrap inputs plus source-aware diagnostics across 15 core VMs and multiple
  long-running NICo state machines.
