# Common mutation pipeline and lifecycle semantics

Status: in progress; phases 1 through 5 complete, phase 6 cleanup next

Priority: HIGH

The current workflow inventory and accepted pipeline and failure contract are
now durable in [docs/mutation-pipeline.md](../docs/mutation-pipeline.md), with
the corresponding design and testing rules linked from `docs/design.md` and
`docs/testing.md`. Phase 3 added typed plans for machine creation and lifecycle
transitions, canonical machine input resolution, and one `MachineService`
application boundary used by imperative and stack callers. Machine plans also
implement the small common read-only plan contract without sharing an executor
or forcing other resources into the machine method set. Phase 4 added the
corresponding `StackService` and secret-free typed plans for `up`, `stop`, and
`down`, with whole-stack ownership, drift, dependency, and order validation
before stack-owned resources are mutated. Phase 5 added typed `ExportService`
and `PairingService` plans, stale-plan checks, retained compensation failures,
and explicit export observation classification without introducing a shared
executor for their different failure contracts.

## Motivation

Machine, stack, network, pairing, image, and future storage operations each
need some combination of input resolution, validation, planning, durable state
change, runtime mutation, rollback, and reconciliation. Those stages exist
today, but their order and failure contracts are distributed across command and
resource packages. This increases the number of control-flow variants that
must be understood and tested.

VM should standardize the operation stages and their guarantees while keeping
resource-specific behavior explicit.

## Scope

- Document a common `resolve -> validate -> plan -> apply -> reconcile` model
  for mutating workflows, including which stages are optional.
- Require validation and conflict detection before the first durable or runtime
  mutation whenever the operation permits it.
- Define transaction boundaries, idempotency, rollback, resumability, and
  post-failure observation requirements for each resource family.
- Use typed, resource-specific plans that can be inspected in tests before
  application.
- Reuse small execution and compensation utilities only after at least two
  workflows demonstrate identical semantics.
- Align machine lifecycle, stack ownership, network pairing, and reconciliation
  terminology.

## Non-goals

- Removing lifecycle, pairing, network, stack, or image features.
- Building a universal workflow engine, durable job queue, daemon, or event
  system.
- Forcing read-only commands or simple single-row mutations through unnecessary
  stages.
- Hiding resource-specific ordering behind untyped callbacks.
- Adding public dry-run behavior before plans are stable enough to expose.
- Weakening transaction, rollback, reconciliation, or diagnostic safeguards to
  shorten code.

## Proposed CLI and data model

Existing commands retain their syntax and behavior. A future public plan output
may build on this work, but is not required for acceptance.

Each non-trivial mutating use case produces a resource-specific plan containing
canonical target identities, prerequisites, intended state changes, ordered
runtime effects, compensation policy, and reconciliation requirements. Plans
must not contain raw secrets or presentation strings. Applying a plan returns a
typed result and observation data or a structured error that identifies the
failed semantic stage.

State remains authoritative for durable intent, while reconciliation derives
observed runtime status rather than overwriting desired configuration.

## Implementation phases

1. Completed 2026-08-17: inventory mutating workflows and record their current
   stage ordering, transactions, rollback, idempotency, and reconciliation
   behavior in `docs/mutation-pipeline.md`.
2. Completed 2026-08-17: write the accepted pipeline and failure guarantees
   into design and testing documentation, explicitly recording justified
   exceptions and current migration gaps.
3. Completed 2026-08-17: model and test typed plans for machine creation and lifecycle
   using the canonical machine specification and application boundaries.
   Lifecycle transitions now plan canonical identity, state prerequisites,
   ordered effects, compensation, and reconciliation before applying. Create
   and run now plan the resolved machine/image identities, catalog and image
   prerequisites, storage and registration effects, nested start effects, and
   compensation before applying; the secret-bearing resolved request remains
   separate from the plan. Imperative and stack creation now consume the
   canonical machine specification, and stack drift compares that resolved
   desired state with the durable registration. A single resource service now
   exposes both core lifecycle and machine-specific operations to the CLI while
   private creation and transition executors preserve their focused behavior.
4. Completed 2026-08-17: apply the same conventions to stack up, stop, and down
   without breaking whole-stack ownership, dependency order, or partial retry
   behavior. Stack target resolution now assigns canonical IDs and validates
   references and ownership before image preparation. A typed, secret-free
   plan validates every resolved machine specification before creating a
   network, then applies resource actions in dependency order through composed
   machine and network capabilities. Stop validates all selected ownership
   before applying in reverse dependency order. Down preflights pair and
   external-consumer dependencies before stopping anything, then destroys
   machines in reverse dependency order and networks in reverse name order.
   Resolved machine specifications remain in a separate apply request because
   they can contain guest environment values.
5. Completed 2026-08-17: evaluate network export and pairing against the model.
   Network export and unexport now use a typed `ExportService` plan that records
   stable identity, ordered durable/runtime effects, compensation, and required
   observation before applying. Pair offer, accept, complete, reconcile,
   cancel, and remove use secret-free typed plans through `PairingService`,
   while generated private keys remain apply-only artifacts. Both services
   reject stale plans before their first effect. Export rollback failures and
   pair-key cleanup failures retain the apply error as the primary cause and
   the cleanup error as a related cause; successful export followed by failed
   observation is explicitly reported as committed intent with incomplete
   inspection. No shared executor or compensation helper was extracted:
   exports restore declarative intent around idempotent runtime, while pair
   exchange publishes a unique artifact and pair removal intentionally keeps
   partial, retryable progress.
6. Add invariant tests and remove obsolete control-flow helpers after all
   migrated workflows meet the documented guarantees.

## Verification strategy

- Failure-injection tests before and after every durable or runtime mutation.
- Idempotent retry tests for interrupted and partially observed operations.
- Tests proving validation failure leaves state and runtime unchanged.
- Rollback tests that preserve the original classified cause and report any
  cleanup failure without double-rendering.
- Reconciliation tests that distinguish desired state, observed state, and
  stale observations across process restarts.
- Existing stack, pairing, network, machine, and image live acceptance through
  `build/bin/vm --state-dir .state`.

## Acceptance criteria

- Every non-trivial mutating workflow documents its stages and failure
  guarantees using consistent terminology.
- Machine and stack mutations construct typed plans before application.
- Equivalent failure points have consistent transaction, rollback, diagnostic,
  and retry behavior across migrated resource families.
- Resource-specific logic remains readable without a generic workflow DSL.
- No supported CLI behavior or feature is removed as part of convergence.

## Risks

- A common abstraction can erase meaningful differences between host runtime,
  SQLite, remote peers, and artifact storage.
- Persisting plans prematurely could create a second state model and imply a
  daemon or job-resumption contract.
- Broad mechanical conversion can introduce lifecycle regressions despite
  superficially uniform code.
- Overly strict stage ordering may not fit operations that must observe the
  runtime before validation can complete.

## Unresolved decisions

- Whether stack reconciliation should consume individual resource plans or one
  stack-owned composite plan.
- No two migrated workflows yet justify a shared execution utility. Revisit
  only when a later resource demonstrates the same effect ordering and failure
  semantics as an existing plan.

## Decisions recorded during phases 1 and 2

- Plans remain ephemeral initially. Durable plan identity requires a separate
  demonstrated retry or coordination need.
- A successful mutation followed by failed observation remains successful and
  reports incomplete observation with an inspect or reconcile action.
- The apply failure remains the primary wrapped cause. Compensation failures
  are related causes and change the summary only when saved and external state
  may disagree.
