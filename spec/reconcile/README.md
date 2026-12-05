# Reconcile engine contract

A key denotes a lock domain. Independent keys can run at the same time.
Requests for a key share one runner. The lock covers resource-side work.
A desired-state write and a snapshot read can both finish while that runner
is waiting. There is no global worker limit in this model.

## Transitions

- `Change` commits desired revisions for a nonempty set of keys in one step.
  A revision ahead of the acknowledged revision is itself a durable request
  for work. The transaction optionally interrupts the affected active runners.
- `Tick` requests a periodic check. A pending tick joins a pass already in
  progress. `Drift` changes the resource independently of the engine.
- `Claim` captures the current revision. `Retarget` lets the same runner
  pick up the latest revision at an interruptible boundary. An ordinary
  update can supersede the captured revision before completion.
- `Checkpoint` applies a new intent once and records the performed revision.
  Subsequent periodic checks sample the physical state. For example, a guest
  may power itself off after a successful boot while desired state is running.
- `Ack` publishes the captured sample, timestamp, and acknowledged revision
  together if the revision still matches. `Superseded` discards a stale
  observation and leaves the newer revision pending. Drift between sampling
  and ACK can make even a successfully committed observation stale.
- `Crash` drops all runners. Durable demand and checkpointed effects survive.
  A restarted runner can repeat the idempotent check.
- `Ps` returns a projection of one committed database state across all keys.
  From the scheduler's perspective it is a stuttering step. It can occur
  anywhere, including between a checkpoint and its ACK.

## Checking the model

From the repository root with the TLA+ tools jar available:

```sh
java -cp "$TLA_TOOLS_JAR" tlc2.TLC -workers 2 -metadir "$(mktemp -d)/states" \
  -config spec/reconcile/Reconcile.cfg spec/reconcile/Reconcile.tla
```

The supplied configuration explores two keys, two changes per key, one
optional daemon crash, and arbitrarily many reads, ticks, and drift events.
The completion clock saturates at one to distinguish never completed from
completed. It represents the atomic publication point, not wall-clock age.

TLC checks consistency of committed results, eventual coverage of every
requested revision, service of periodic checks, and eventual publication of a stable
physical state even when it differs from the desired state. Weak fairness per key assumes a continuously runnable handler gets
execution time and periodic timers eventually fire. There is no latency
bound. Go scheduler behavior, SQLite lock contention, and non-idempotent
device operations such as issuing a physical reboot need implementation
tests. This model treats snapshot isolation and transactional writes as
storage guarantees and assumes a handler eventually reaches a safe boundary.
