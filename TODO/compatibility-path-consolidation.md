# Compatibility-path inventory and consolidation

Status: planned; coordinated with `TODO/release-and-compatibility.md`

Priority: HIGH

## Motivation

VM already accepts compatibility aliases, legacy configuration forms, older
persisted state, artifact fallbacks, and protocol versions. These behaviors are
important when users and long-lived labs depend on them, but compatibility
branches distributed through ordinary domain and orchestration code increase
the number of paths every feature must preserve.

VM should inventory and test its compatibility promises, normalize supported
legacy inputs at explicit boundaries, and keep core logic operating on current
canonical forms. No compatibility behavior should disappear merely because it
is old.

## Scope

- Inventory compatibility behavior across CLI aliases, YAML and project
  configuration, SQLite migrations, image artifacts, network-pair protocols,
  persisted fallback fields, and migration-only data from retired features.
- Classify each path as supported, deprecated with a published window,
  migration-only, or undocumented internal behavior.
- Add characterization fixtures for every supported old representation.
- Move decoding and normalization into explicit boundary adapters so current
  domain and application code receive canonical values.
- Centralize schema and protocol version declarations and compatibility tests.
- Define evidence and release-policy requirements before any deprecation or
  retirement proposal.

## Non-goals

- Removing a feature, alias, schema, migration, or fallback without an approved
  compatibility decision.
- Squashing released migrations or making older durable state unreadable.
- Treating undocumented behavior as safe to delete without checking consumers
  and accepted workflows.
- Supporting arbitrary future or corrupt formats through permissive decoding.
- Replacing the release and compatibility policy planned separately.
- Adding a network compatibility service or automatic remote upgrade system.

## Proposed CLI and data model

Existing CLI and file formats remain accepted according to their classified
contract. Compatibility aliases normalize to the same typed command request as
their canonical spelling. Legacy configuration and artifacts decode into
current versioned input models before validation or application logic runs.

Maintain a reviewed compatibility inventory containing surface, versions or
forms, owner, support class, normalization boundary, fixtures, and planned
decision date. Runtime schema and protocol version constants have one owner;
they are not inferred from scattered branches.

## Implementation phases

1. Search code, tests, migrations, and documentation for aliases, legacy forms,
   version checks, fallbacks, and dual-read or dual-write behavior.
2. Build the compatibility inventory and reconcile it with
   `TODO/release-and-compatibility.md` before changing behavior.
3. Add missing fixtures and upgrade tests for every supported path.
4. Consolidate CLI and configuration aliases at parse boundaries.
5. Consolidate persisted-state, artifact, and pairing compatibility at
   their respective decode or migration boundaries.
6. Propose deprecation or retirement only as separate reviewed changes with
   release notes, detection, migration guidance, and the promised support
   window.
7. Update durable compatibility documentation and keep the inventory current
   as new versions are introduced.

## Verification strategy

- Golden fixtures for every supported SQLite schema, YAML form, image artifact,
  and network-pair protocol version, including migration-only retired fields.
- Tests proving legacy and current inputs normalize to equivalent canonical
  values where their semantics are equivalent.
- Exact tests for canonical and compatibility CLI aliases, including warnings
  only when policy authorizes them.
- Upgrade tests that preserve resource identity, ownership, and protected
  values.
- Negative tests for unsupported future versions and malformed legacy inputs.
- Clean-state and upgraded-state acceptance through the repository-built CLI.

## Acceptance criteria

- Every compatibility path has an explicit owner, support classification,
  normalization boundary, and test fixture.
- Core application and domain logic does not branch on legacy representation
  after boundary normalization.
- Supported persisted state and public formats remain usable for their promised
  windows.
- Any proposed removal is independently reviewed under the release policy and
  includes detection, migration, rollback, and release communication.
- Contributors can identify the compatibility impact of a change from one
  maintained inventory.

## Risks

- An incomplete inventory can turn code consolidation into accidental feature
  removal.
- Normalizing too early can lose source information needed for precise
  diagnostics or migration.
- Keeping every discovered behavior indefinitely can freeze accidental formats.
- Dual readers without canonical writes can perpetuate rather than reduce
  compatibility complexity.

## Unresolved decisions

- Where the compatibility inventory should live after this TODO is complete.
- Which current aliases and fallback fields are already public commitments?
- How will use of deprecated forms be detected without telemetry or disclosure
  of sensitive configuration?
- Which prerelease state schemas must remain directly upgradeable?
- When should compatibility normalization preserve original spelling or version
  for inspection and diagnostics?
