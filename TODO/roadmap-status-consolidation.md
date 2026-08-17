# Roadmap and implementation-status consolidation

Status: planned

Priority: HIGH

## Motivation

The repository has a large set of detailed TODO plans and a long
`docs/implementation-status.md` narrative. Both contain useful information, but
it is difficult to see which capabilities are implemented, partially accepted,
actively planned, dependent on other work, or deliberately deferred. That
planning overhead makes the product appear less coherent and makes overlapping
work easier to start accidentally.

VM should retain its feature plans and verification evidence while providing
one concise, maintained view of capability status, priority, dependencies, and
next decision.

## Scope

- Inventory every TODO and implemented capability without changing feature
  scope during the inventory.
- Define a small, consistent status and priority vocabulary.
- Add a concise roadmap index linking each independently deliverable TODO.
- Convert the top of `docs/implementation-status.md` into a capability and
  verification matrix with links to durable contract documentation.
- Preserve detailed historical acceptance evidence in an appropriate bounded
  section or archive rather than duplicating it throughout the matrix.
- Identify duplicate, superseded, blocked, and unowned plans for explicit
  follow-up decisions.
- Record dependencies between high-priority internal simplification and feature
  work.

## Non-goals

- Removing or deprioritizing features solely to shorten the roadmap.
- Combining unrelated deliverables into broad umbrella TODOs.
- Replacing each TODO's required design, verification, risk, and decision
  detail with a one-line table.
- Claiming implementation or acceptance without repository evidence.
- Turning the TODO directory into release notes or durable product contracts.
- Automatically deriving status from issue trackers or external services.

## Proposed CLI and data model

There is no CLI or runtime data-model change.

Add a repository roadmap index with one row per TODO: title, status, priority,
dependencies, owner or decision point when known, and link. Use an intentionally
small vocabulary such as `proposed`, `planned`, `in progress`, `blocked`, and
`accepted`, with `HIGH`, `MEDIUM`, and `LOW` priorities defined in the index.

The implementation-status matrix records capability, implementation state,
unit or orchestration coverage, live-acceptance evidence, supported boundary,
and durable documentation. Detailed evidence remains reviewable without making
the summary itself chronological prose.

## Implementation phases

1. Inventory TODO files, durable documentation, implementation-status claims,
   and their supporting tests or acceptance records.
2. Define status and priority vocabulary and normalize metadata without
   changing the substance of individual plans.
3. Add the roadmap index and identify duplicate or dependency relationships for
   review.
4. Introduce the implementation-status matrix and link every claim to tests,
   acceptance evidence, or durable documentation.
5. Move superseded chronological detail to a clearly labeled bounded history
   section or archive while preserving meaningful evidence.
6. Document the maintenance rule for updating a TODO, accepting a feature, and
   transferring lasting contracts to `docs/`.

## Verification strategy

- Scripted link and file-existence checks for every roadmap and matrix entry.
- Review each implemented or accepted claim against tests, live-acceptance
  records, or durable documentation.
- Verify each TODO still contains all sections required by `AGENTS.md`.
- Check that no TODO disappears without either a replacement plan or accepted
  contract and implementation-status entry.
- Run Markdown formatting or link checks available in the repository plus
  `git diff --check`.

## Acceptance criteria

- A contributor can identify active high-priority work, dependencies, and
  implementation state from one concise index.
- Every TODO appears exactly once in the roadmap index and retains its detailed
  independent plan.
- Every implementation-status claim links to evidence or is explicitly marked
  as unverified or partial.
- Historical evidence is preserved without obscuring the current capability
  matrix.
- The documentation states who updates status and what change completes and
  removes a TODO.

## Risks

- Metadata can become another stale document if updates are not part of normal
  acceptance work.
- Compressing narrative can discard context needed to reproduce a difficult
  live acceptance.
- Priority labels can imply commitments that have not been agreed.
- A broad cleanup can conflict with feature branches editing the same TODOs or
  implementation-status document.

## Unresolved decisions

- Whether the roadmap index belongs at `TODO/README.md` or in a top-level
  roadmap document.
- Whether accepted work appears in the roadmap index or only in the
  implementation-status matrix.
- How much chronological live-acceptance evidence should remain in the main
  document versus a dated archive?
- Whether priority is mandatory metadata for every existing TODO.
- Whether owners are people, packages, milestones, or intentionally omitted in
  a single-maintainer repository.
