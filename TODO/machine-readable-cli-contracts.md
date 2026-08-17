# Machine-readable CLI contracts

Status: planned

## Motivation

Automation currently depends on command-specific output support and human text.
A consistent, versioned structured-output contract is needed before external
scripts, editors, operators, and diagnostic tooling can safely build on `vm`.

## Scope

- Add consistent `--format text|json` behavior to read-only commands.
- Version structured documents and stabilize resource identity fields.
- Define exit-code and structured diagnostic classifications.
- Publish JSON Schema for stack YAML, project configuration, and CLI documents.
- Provide normalized configuration suitable for review without resolving
  protected values.
- Keep text output optimized for humans independently of JSON compatibility.
- Add schema discovery and editor-integration documentation.

## Non-goals

- Freezing every text column or whitespace detail as a machine API.
- Exposing internal SQLite rows or Go domain structs verbatim.
- Adding a daemon, REST API, or stable public Go library in the first phase.
- Including secret values, private keys, or raw wrapped causes.
- Making mutating commands accept arbitrary JSON request bodies.

## Proposed CLI and data model

```sh
vm list --format json
vm inspect --format json node1
vm stack plan --format json
vm stack config --format json
vm schema stack
vm schema output vm.inspect.v1
```

Every document contains a schema identifier and version plus a command-specific
payload. Structured errors contain stable code, summary, ordered fields, and an
optional hint; debug causes remain excluded. Durations and timestamps use one
documented representation.

## Implementation phases

1. Inventory command output, consumers, and existing JSON shapes.
2. Specify common envelopes, identifiers, time/duration rules, and errors.
3. Convert list, inspect, image, network, profile, health, and stack read paths.
4. Publish generated or hand-audited JSON Schemas and golden fixtures.
5. Add stack and project configuration schemas with editor examples.
6. Document compatibility and deprecation rules under the release policy.

## Verification strategy

- Golden JSON fixtures and schema validation for empty and populated resources.
- Tests proving text output changes cannot alter JSON documents accidentally.
- Redaction canaries across errors, environment references, pairing, and debug
  metadata.
- Unknown-format and incompatible-schema diagnostics.
- Consumer smoke tests using `jq` and one schema-aware editor configuration.

## Acceptance criteria

- Every read-only resource and stack inspection command has structured output.
- Published documents validate against versioned schemas.
- Automation can identify resources without parsing text tables.
- Structured diagnostics retain stable classifications without leaking causes.
- Stack YAML receives useful editor validation without weakening runtime parsing.

## Risks

- Premature schemas can preserve accidental implementation details.
- Command-specific exceptions can make the API inconsistent despite JSON output.
- Large nested documents can be expensive or awkward for shell consumers.
- Schema generation can drift from actual encoders if not verified together.

## Unresolved decisions

- One common envelope versus direct command-specific JSON objects.
- Whether newline-delimited JSON is needed for large listings or future events.
- Whether schema versions follow CLI releases or evolve independently.
- Which mutating commands should eventually emit structured results.
- Whether YAML schema is generated from Go types or maintained as a reviewed
  public contract.
