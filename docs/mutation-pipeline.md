# Mutation pipeline and lifecycle semantics

This document defines the common model for non-trivial mutations and records
the behavior that exists while resource families migrate to it. It applies to
machine, stack, network, pairing, and image workflows. Public command syntax
does not depend on the internal stage boundaries.

## Pipeline contract

The common vocabulary is `resolve -> validate -> plan -> apply -> reconcile`.
A simple mutation may implement adjacent stages in one function, but it must
preserve their guarantees.

| Stage | Responsibility | Mutation allowed |
| --- | --- | --- |
| Resolve | Parse already-adapted operator intent and replace names or prefixes with canonical resource identities and immutable inputs. | No |
| Validate | Check permissions, prerequisites, conflicts, ownership, state transitions, and all other constraints knowable before application. Read-only runtime observation is allowed. | No |
| Plan | Produce a typed, resource-specific description of prerequisites, intended durable changes, ordered external effects, compensation, and required observation. | No |
| Apply | Recheck race-sensitive prerequisites and perform the planned durable, filesystem, runtime, or remote effects in their declared order. | Yes |
| Reconcile | Observe independently from saved intent, repair disposable runtime where authorized, and update only observed state or runtime locators. | Yes, within the declared desired configuration |

Plans are initially ephemeral. They are reconstructed for each command attempt
and are not a second durable state model. A plan contains canonical identities
and presentation-neutral facts, but not raw credentials, guest environment
values, formatted diagnostics, writers, or command flag objects. Durable plan
identity requires a separate demonstrated retry or coordination need.

## Resource and service boundaries

Domain resources are passive data. A `Machine`, `Network`, `Image`, or other
domain value is a saved or observed snapshot; it does not start, destroy, or
otherwise mutate itself. Resource services own resolution, validation,
planning, application, compensation, and resource-specific operations.

Services use the same pipeline vocabulary, but they are not required to
implement one universal lifecycle interface or expose the same method set.
Operations such as machine freeze, network export, and image push remain typed
capabilities of the service that owns them. The CLI wires services statically
and invokes those methods rather than registering callbacks on domain values.

Resource-specific plans expose a small read-only common view containing their
resource identity, operation, ordered steps, and reconciliation policy. Their
typed targets, prerequisites, compensation, apply inputs, and results remain
resource-specific. The common plan view is an inspection boundary for tests
and lifecycle tooling, not an untyped executor or serialization contract.

## Failure guarantees

### Validation and transaction boundaries

- Resolve, validate, and plan complete before the first durable or external
  mutation whenever the required information is available in advance.
- Race-sensitive state checks are repeated inside the focused SQLite write
  transaction that records the mutation. A prior read is not a lock.
- Filesystem, process, kernel, QMP, registry, and peer I/O do not run while a
  SQLite write transaction is open. A transaction records one consistent state
  change; it does not provide atomicity with an external system.
- State-owned immutable artifacts may be prepared before their catalog
  transaction when they are unreachable from durable state, uniquely named,
  durably written, and removed if publication fails.
- A declarative resource records durable intent, including an applying marker
  when interruption must be visible, before realizing disposable runtime.
  Imperative machine lifecycle may act on runtime first because saved
  `Machine.State` is the last known runtime state rather than a desired-power
  declaration.

### External effects and compensation

Every external effect must have at least one of these properties:

- it is idempotent for the canonical resource identity and intended state;
- a bounded compensation restores the pre-apply state; or
- durable state exposes incomplete application and reconciliation can safely
  resume it.

Compensation is attempted in reverse effect order. The error that caused apply
to fail remains the primary wrapped cause. Cleanup failures are retained as
related causes and change the summary only when saved and external state may
now disagree. Compensation is never reported as successful unless every
required cleanup completed.

Multi-resource commands may retain successful earlier resources when a later
resource fails. That partial progress is an explicit resumability contract,
not transaction rollback. A retry must recognize already-converged resources
by canonical identity and declared ownership.

### Observation and reconciliation

- Desired configuration and observed runtime are separate. Reconciliation may
  replace stale PIDs, interfaces, cached probe results, and last-known runtime
  state; it does not rewrite machine specifications, stack ownership, peer
  identity, export intent, or image identity to match accidental runtime.
- A successful mutation followed by an observation failure remains a
  successful mutation with incomplete observation. The returned diagnostic
  states the committed or realized state and gives an inspect or reconcile
  action; it does not compensate a valid mutation merely because inspection
  failed.
- Reconciliation is safe to repeat after interruption. It compares the
  observation token used to make a decision, such as a QEMU PID file, before
  clearing or replacing saved runtime state.
- Readiness and health are post-apply observations. Their failure does not stop
  or delete a successfully started machine.

### Error ownership

The nearest semantic boundary classifies an OS or third-party failure and
wraps its cause. Lower layers return errors; the command boundary renders each
error once. A failed stage is named in structured context when the summary
alone does not make it clear. Plans never contain diagnostic presentation.

## Current workflow inventory

The inventory below describes the implementation as of 2026-08-18. “State
transaction” means one serialized SQLite `BEGIN IMMEDIATE` transaction. An
arrow describes externally observable order, not one cross-system transaction.

### Machines

| Workflow | Current stage and mutation order | Rollback, retry, and observation |
| --- | --- | --- |
| `create` | Resolve the optional image from the catalog; reconcile runtime; construct and validate NIC, resource, and probe inputs; construct a typed creation plan; preflight catalog conflicts; clone a disk and create a config drive when planned; transactionally recheck conflicts and add the stopped machine. | Prepared storage is removed after disk, config-drive, or registration failure. Cleanup failures retain the apply failure as their primary cause. A name conflict is detected before storage preparation and makes retry non-idempotent until the caller selects the existing machine or another name. |
| `run` | Resolve the required image from the catalog; reconcile runtime; validate the complete machine registration; construct a typed creation plan containing the nested lifecycle-start effects; preflight catalog and backing-image health; prepare storage; add stopped state; prepare networking; start QEMU; then update state to running. Optional readiness runs after the lifecycle mutation. | Disk and config-drive failures remove partial storage. A conclusively compensated start failure removes the machine row and storage in planned order. Possible runtime disagreement preserves the registration and storage for inspection; a failed row removal likewise preserves storage. Cleanup failures are retained as related causes. Readiness failure deliberately leaves the machine running. |
| `clone` | Reconcile; construct a typed, secret-free clone plan from a stopped source definition and a new canonical identity; apply re-resolves and rechecks the complete source definition before I/O; copy the disk and prepare a config drive; then transactionally recheck the source snapshot and register the clone. | Disk, config-drive, or registration failure removes partial clone storage. Cleanup failures retain the apply failure as their primary cause. A source change before I/O has no effect; a change during storage preparation prevents registration and cleans storage. There is no durable in-progress marker. |
| `start` | Reconcile; construct a typed plan that requires stopped state and a healthy pinned image; apply re-resolves and rechecks the source state; prepare network runtime; start QEMU; update runtime and running state in one state transaction. | Backend-start failure releases prepared networking. State failure stops QEMU and releases networking in planned order; cleanup failure remains a related cause and reports possible runtime disagreement. Retrying after complete compensation starts normally. |
| `stop` / `kill` | Reconcile; construct a typed plan from running or frozen state; apply re-resolves and rechecks the exact source state; optionally unfreeze; stop or kill QEMU; release networking; update stopped state and clear runtime and observations. | Runtime mutation is not reversed. Network-release or state failure reports a stopped runtime with stale saved state and directs inspection/reconciliation. Stop failure after resuming a frozen VM reports the possible running/frozen disagreement. |
| `freeze` / `unfreeze` | Construct a typed plan from the resolved UUID and required transition; apply re-resolves and rechecks the source state; perform QMP control outside SQLite; then transactionally recheck and save the result state. | A stale plan fails before QMP. A failed state transaction after QMP succeeds reports possible runtime disagreement and directs inspection. |
| `publish` / `unpublish` | Reconcile; parse the operator input into a typed request; construct a machine publication plan that snapshots lifecycle and publication state; apply re-resolves and rechecks that snapshot; mutate the live QEMU forwarding table when required; then update the machine publication list in one state transaction. | A stale plan fails before QMP. Publish compensates a failed state update by unpublishing. Unpublish has no inverse compensation; a failed state update reports possible disagreement. Stopped-machine publication clearing mutates only saved state. |
| `destroy` and forced image-dependent destruction | Reconcile; construct a typed destruction plan that snapshots identity, ownership, lifecycle/runtime tokens, publications, and the state-owned storage target; validate explicit force, publication-cleanup, and stack-managed policies; apply re-resolves and rechecks the snapshot; optionally clear publications and apply the nested kill plan; remove the machine row transactionally; then remove its storage. Multiple targets run left to right. | A stale plan changes nothing. Publication cleanup and kill are intentionally partial and retryable if a later effect fails. Earlier targets remain deleted on later target failure. Storage failure leaves a diagnosed orphan after state deletion. Forced image deletion can partially destroy dependent machines before a later failure. |
| runtime and probe reconciliation | Snapshot machines; observe QEMU; release networking for dead runtimes; atomically clear only rows whose PID-file token still matches. Probe saves compare boot IDs before replacing a cached observation. | Runtime cleanup may precede the state transaction. A release failure stops the pass; a state failure reports runtime already cleaned. Token comparison prevents an old pass from clearing a restarted VM. |

Machine creation plans contain canonical machine and image identities,
prerequisites, presentation-neutral steps, compensation, and reconciliation
policy. The already-resolved creation request remains separate because it may
contain guest environment values; those values are never copied into the plan.
`run` embeds the lifecycle start plan before any storage, catalog, network, or
runtime effect and applies that same plan after the stopped registration is
published.

Machine clone is another typed `MachineService` capability. Its plan contains
only canonical identities, a source-definition digest, ordered effects, and
compensation; guest environment values remain in the resolved source and are
never copied into the plan. The store repeats the stopped-state and exact
source-snapshot checks inside the clone transaction so storage prepared from
one definition cannot be registered against a concurrently changed source.

Port publications are machine-specific service capabilities rather than a
cross-resource lifecycle method. Their plans expose machine identity, operation,
ordered runtime and state effects, compensation, and reconciliation policy.
The CLI retains publication syntax parsing and rendering; `MachineService` owns
lookup, validation, stale-snapshot rejection, QMP mutation, state updates,
rollback, listing, and bulk clearing for destruction workflows.

Machine destruction is also a typed `MachineService` capability. The plan keeps
guest environment data out while exposing the canonical machine and storage
identities, ordered publication/runtime/state/filesystem effects, and
reconciliation policy. Explicit request policy distinguishes ordinary CLI
destruction, forced dependent cleanup, and stack-authorized teardown. Apply
rechecks the complete lifecycle, runtime, ownership, and publication snapshot
before its first effect. The SQLite removal preconditions are exposed as a
read-only store validation and are enforced again by the removal transaction.

### Stacks

| Workflow | Current stage and mutation order | Rollback, retry, and observation |
| --- | --- | --- |
| `stack build` | Validate stack configuration, then invoke declared image builds sequentially. | Successful earlier image versions remain published if a later build fails. A retry advances only the builds it invokes again. |
| `stack up` | Resolve guest environment, canonical network and machine identities, image references, and ownership; optionally perform independent image builds; resolve every desired machine specification; then construct a typed whole-stack plan that validates all machine drift. Apply rechecks every planned present or absent machine and network before its first effect, creates planned networks, creates or starts machines in dependency order, waits for readiness where requested, and finally observes export drift. | Existing owned resources are planned as retain or start actions, making partial progress retryable. A changed snapshot mutates nothing. There is no whole-stack transaction or rollback after application starts. Image builds remain independent preparatory mutations because their resulting immutable image identities are required to finish the up plan. |
| `stack stop` | Resolve every selected machine, including absent and already-stopped prerequisites, and validate all ownership into a typed plan. Apply rechecks every selected snapshot before stopping planned machines in reverse dependency order. | A changed identity, owner, or state mutates nothing. Earlier planned stops remain on an apply failure after execution starts, and retry resumes from newly observed state. |
| `stack down` | Snapshot stack-owned machines and networks selected by the current file; classify same-stack resources omitted from the file as retained orphans; preflight network-pair and retained-machine dependencies; construct a typed plan; recheck the selected identities, lifecycle states, and dependencies before the first effect; stop or kill selected machines in reverse dependency order; invoke stack-authorized machine destruction plans for publication, row, and storage cleanup; then delete selected networks in deterministic reverse-name order. `--remove-orphans` expands selection and whole-owned-set revalidation to every resource carrying the stack marker. External and merely referenced networks are retained. | A changed selected snapshot or dependency mutates nothing. Concurrent changes to retained orphans do not block unrelated declared teardown; `--remove-orphans` instead fails closed if the complete owned set changes. Progress is intentionally partial and retryable after application starts. Network runtime deletion failure restores its row when possible. Machine storage deletion after row removal can leave a storage orphan. |

Stack ownership is the durable retry boundary. It is not evidence that all
stack resources committed atomically.

Stack plans contain canonical resource identities, actions, ordering,
readiness policy, and post-apply observation requirements. Resolved machine
specifications remain in a separate apply request because guest environment
values may contain secrets. Applying a stack plan composes the machine and
network resource capabilities through `StackService`; it does not make those
services implement a shared executor interface. The stack plan remains the
whole-stack ownership and ordering boundary, while its runtime adapter invokes
the relevant resource services; there is no persisted hierarchy of subplans.

### Networks and exports

| Workflow | Current stage and mutation order | Rollback, retry, and observation |
| --- | --- | --- |
| network create | Construct a typed network creation plan from validated name and MTU plus a canonical identity; apply registers the network in one state transaction. Runtime is created lazily by a consumer. Direct CLI and stack creation use the same service with explicit stack ownership in the request. | Uniqueness is transactional. Repeating the command reports the existing-name conflict rather than silently adopting it. |
| network attachment | Resolve each network; create or recover its namespace and bridge; publish a namespace PID with compare-and-swap so concurrent creators converge on one canonical anchor; create and open TAPs; pass them to machine start. | A losing creator stops its superseded anchor and retries with the winning PID. Stale PID clearing is also compare-and-swap and cannot erase a newer claim. Preparation cleans earlier TAPs and newly started namespace holders on failure. Release is idempotent and retains a namespace while another machine, pair, or visible export consumes it. |
| network destroy | Reconcile; construct a typed destruction plan that snapshots identity, ownership, and the runtime locator; apply rechecks that snapshot and dependencies, removes the row transactionally, then deletes owned bridge/namespace runtime. Direct CLI teardown rejects stack ownership; stack teardown passes explicit authorization through the same service. | A stale plan changes nothing. Runtime failure attempts to restore the network row. Restore failure retains both causes and reports state/runtime disagreement. The runtime delete is otherwise safe to repeat. |
| export | Resolve the network and backend; construct a typed plan containing the stable export identity, applying marker, runtime publish, ready intent, compensation, and observation; recheck the planned state; add or update `applying`; publish the host veth idempotently; save visible/ready; observe and render. | A stale plan fails before mutation. Runtime failure removes a new row or restores the previous ready row. Compensation failure retains both causes and reports possible state/runtime disagreement. Final state failure reports exported runtime with stale hidden state. Post-commit observation failure preserves visible/ready intent and directs inspection. |
| unexport | Resolve the durable identity into a typed plan; recheck it; save `applying`; remove the owned host veth and release an unused namespace; save hidden/ready. | A stale plan fails before mutation. Runtime failure restores the prior ready row; compensation failure retains both causes. Final state failure reports hidden runtime with stale visible state. |
| export reconciliation | A typed `ObservationService` reconciles global runtime state, materializes the default network when required, joins saved networks and exports, resolves inspect targets, and observes runtime independently from desired state for `network list`, `inspect`, and `reconcile`. Stack drift checks still select stack-relevant exports separately. `network reconcile` reports every desired/observed pair but does not apply repairs. | Observation uses bounded runtime calls and classifies failures without changing desired state. Repeating export or unexport performs the available convergence. A dedicated apply-style reconcile remains a migration decision. |

### Network pairs

| Workflow | Current stage and mutation order | Rollback, retry, and observation |
| --- | --- | --- |
| offer / accept | Validate network, token material, advertised endpoint availability, MTU, VNI, addresses, transport settings, and existing pair into a secret-free typed plan; recheck the planned absence or exact idempotent identity; generate a key; durably write the private key; add the pair and segment in one state transaction. | A stale plan fails before key generation. State failure removes the private key; cleanup failure is retained with the registration cause. An identical pending offer or accepted offer returns the existing identity and token; changed endpoint, listen-port, or keepalive settings require removal before a new exchange. |
| complete | Validate the response and pending snapshot into a typed plan; recheck that snapshot; update peer identity and configured/not-applied state transactionally; then plan and attempt runtime reconciliation through the same service. | Repeating an identical response is idempotent. A stale plan changes nothing. Runtime failure emits a warning and retains configured intent for explicit reconciliation. |
| list / inspect / hint / reconcile | `PairingService` resolves saved pairs and applies bounded fresh runtime observation. Hint classifies the next operator action without mutation. Reconcile validates configured v2 state into a typed plan, rechecks it, converges the namespace, WireGuard interface, and VXLAN segment, reloads saved state, and returns the post-apply observation. | Observation remains independent from saved exchange/apply state. An unavailable observer reports `unknown`; missing runtime reports `absent`. Hint prints commands but never applies them. Kernel operations are ownership-checked and mostly convergent. |
| cancel / remove | Typed plans snapshot the pair and ordered destructive effects before application. Cancel or removal of a pending offer deletes its key and row without runtime teardown. Configured removal requires a runtime backend and deletes kernel runtime, then the key, then the state row. | A changed snapshot fails before deletion. Configured state is retained rather than orphaning unremoved runtime. Runtime and key deletion are repeatable. Runtime failure leaves the key and row intact; a later state failure may leave a row whose runtime and key are already absent, and retry can finish removal. Multi-host removal is operator-coordinated, not atomic. |

Network export and pairing deliberately share only the common read-only plan
view. Their compensation mechanics are not identical: export restores prior
declarative intent around idempotent kernel state, offer and accept clean an
unpublished unique key artifact, and pair removal preserves partial destructive
progress for retry. There is therefore no common executor or callback-based
compensation utility.

Network creation and destruction likewise remain typed capabilities of
`NetworkService`; they do not enlarge a universal lifecycle interface. The
stack runtime adapter preserves stack-specific privilege and retry guidance,
while the network service owns lookup, ownership policy, stale-snapshot
rejection, state/runtime ordering, and restoration after runtime failure.

### Images and registry operations

| Workflow | Current stage and mutation order | Rollback, retry, and observation |
| --- | --- | --- |
| build | Construct a typed `ImageService` plan with a canonical image identity and ordered identity/builder/publication effects; preflight legacy-image safety; prepare the managed SSH identity; run the external builder; copy and fsync an immutable content-addressed artifact; rename it into state-owned storage; transactionally repeat legacy-image safety and publish the version/current tag. | A dependency introduced after planning or during the builder run is rejected by the publication transaction. A newly created artifact is removed if catalog publication fails. Identical content reuses an already verified artifact while still allowing a new local build version. |
| import / pull | `ImageService` receives a local path/stream or an already-open registry artifact into owner-only temporary storage; strictly validates manifest, metadata, size, and digest; allocates local identity; and publishes through the immutable artifact/catalog boundary. `ociregistry.TransferService` owns the bounded remote pull, workspace, credential-backed transport, expected hash/architecture handoff, and cleanup before composing that import method. | Temporary input is removed on every exit. Importing the same hash under the already-selected name is idempotent; moving a name to different content requires explicit replacement. |
| delete / prune | Construct a typed `ImageService` plan that snapshots selected versions and dependent machine identities; apply rechecks the complete snapshot before effects. Forced delete invokes machine destruction plans sequentially, then transactionally rechecks the versions and now-empty dependency set, deletes records, repairs current tags, and removes unreferenced artifacts. Prune transactionally rechecks the exact unused non-current set before deleting records and artifacts. | A stale plan changes nothing. Missing artifacts do not block catalog cleanup. Artifact-removal failure reports an orphan after catalog deletion. Force and multi-target operations can leave successful partial progress; retry reconstructs the plan from remaining dependencies and versions. Shared artifact paths remain until their final registration is removed. |
| export / push | `ImageService` resolves and verifies immutable local bytes and either atomically creates a local file/stream or writes a verified envelope for `ociregistry.TransferService`. The registry service owns the bounded workspace, credential-backed transport, remote replacement policy, upload, and typed progress phases. | Local export never overwrites its destination. Registry upload has no cross-system rollback; retry relies on registry content identity and the explicit remote replacement policy. Local state is unchanged. |
| registry credentials | `ociregistry.CredentialService` bounds and validates the stdin secret, then saves or deletes the selected registry credential in the platform store outside VM's SQLite state. | These operations are secret-safe and atomic at the credential-file boundary. They are adjacent to, but not part of, image catalog lifecycle plans. |

Image build, deletion, and pruning are typed `ImageService` capabilities. Build
plans contain no SSH key material and publication rechecks the legacy-image
dependency guard inside the catalog write transaction. Deletion and prune plans
contain canonical name or hash identity, selected version metadata, ordered
catalog/filesystem effects, and only dependent machine identities. Forced
deletion composes `MachineService` through its typed destruction request rather
than duplicating machine cleanup. The state layer repeats candidate and
dependency inspection inside the write transaction; filesystem cleanup begins
only after catalog deletion commits and retains the orphan path on failure.
Local import/export are typed `ImageService` capabilities, including atomic
no-overwrite file export and stream transfer. Registry push/pull are typed
`ociregistry.TransferService` capabilities that compose the local artifact
boundary while retaining their cross-system retry semantics. Credential
login/logout remain separate typed credential-store capabilities rather than
image catalog lifecycle methods.

## Accepted exceptions and migration gaps

The following differences are intentional:

- Stack operations and multi-target deletion retain successful partial
  progress; retries converge by ownership and canonical identity.
- Image builds invoked by `stack up` are independent preparatory
  mutations. The final stack plan is constructed after those builds produce
  immutable image identities and before any stack-owned network or machine
  mutation.
- Readiness, health, and post-apply inspection do not roll back an otherwise
  successful runtime mutation.
- Immutable artifacts are written before their catalog row because they remain
  unreachable and compensable until the atomic publication transaction.
- Registry and peer operations cannot share a transaction with local SQLite;
  their contracts use identity, explicit replacement, and reconciliation.

The following behavior outside the migrated service boundaries still needs
migration under the common model:

- some best-effort rollback writes discard cleanup errors instead of retaining
  them as related diagnostic causes; and
- successful apply followed by failed observation is not yet classified
  consistently in every resource family.

Shared execution or compensation helpers must wait until at least two migrated
resource workflows have identical ordering and failure semantics. The stage
vocabulary is shared now; the workflows remain resource-specific.
