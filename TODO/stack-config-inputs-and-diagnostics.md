# Stack configuration inputs and diagnostics

Status: in progress; structured literal and `valueFrom.env` VM environment inputs implemented, protected secret objects pending

## Motivation

Strict literal YAML is predictable, but larger stacks need protected inputs
and source-aware multi-error diagnostics.

## Scope

- Report source spans and aggregate independent validation errors.
- Validate build/bind paths, symlinks, and allowed path boundaries.
- Add explicit allow-listed environment or input-file values.
- Add protected secret references and redact normalized output.
- Preserve portable path text separately from resolved paths.
- Let VM environment entries use explicit `value` or `valueFrom` sources while
  retaining scalar strings as an input compatibility form.

## Non-goals

- Docker Compose interpolation compatibility.
- Treating `value` or `valueFrom.env` as protected storage. Their resolved
  values remain plaintext machine environment until first-class secrets land.
- Executing shell expressions from YAML.

## Proposed CLI

The first input form is intentionally narrow:

```yaml
vms:
  tower:
    env:
      LAB_MODE:
        value: test
      KUBERNETES_TOKEN:
        valueFrom:
          env: NICO_E2E_KUBERNETES_TOKEN
```

`stack validate` and `stack config` validate and preserve the reference without
reading the process environment. `stack up` resolves every `valueFrom.env`
before performing any build or state mutation and fails if a named variable is
absent. Existing `NAME: string` entries remain accepted and normalize to
`value: string`.

Future forms may add `valueFrom.secret` backed by first-class state objects and
CLI commands. `--env-file` or `--set` remain undecided.

## Data model

Stack plans retain `SourceSpan`, portable paths, resolved paths, and structured
environment sources. Machines retain only resolved runtime environment strings
under the current plaintext guest-environment contract. A later
`SecretReference` must remain opaque in ordinary machine inspection and
normalized config.

## Implementation phases

1. Retain YAML nodes and attach source spans.
2. Add aggregate schema/reference/path diagnostics.
3. Define explicit `value`/`valueFrom.env` grammar, normalization, runtime
   resolution, and pre-mutation missing-input errors.
4. Add first-class secret objects, `valueFrom.secret`, storage protection, and
   end-to-end redaction.

## Verification strategy

Use golden multi-error messages, moved-directory fixtures, symlink escape
tests, missing-input cases, environment-resolution drift cases, normalized
output leak assertions, and future secret-leak assertions for stdout and state.

## Acceptance criteria

- Validation reports independent errors with locations.
- Path security and symlink behavior are documented and enforced.
- Missing process-environment inputs fail before mutation.
- Config output preserves `valueFrom.env` without resolving or revealing it.
- Literal and process-environment values follow the documented plaintext
  machine environment contract.
- Future first-class secret values are protected in state and redacted from
  config and inspection output.
- A large stack can identify the exact VM, NIC, BMC binding, network, build, or
  readiness dependency responsible for a failed plan or launch.

## Risks

Scalar coercion can obscure intent; resolved environment values are plaintext
in current machine state; diagnostics must not echo their contents; strict
path policy may reduce portability.

## Unresolved decisions

- Whether process environment references need a stack-level allow-list beyond
  explicit per-value names.
- Initial secret-object CLI, encryption/password model, provider, and file
  permissions.
- Whether aliases remain permanently prohibited.

## Known consumers

- `TODO/nico-e2e-lab.md` needs protected registry, BMC, Vault, Keycloak, and
  bootstrap inputs plus source-aware diagnostics across 15 core VMs and multiple
  long-running NICo state machines.
