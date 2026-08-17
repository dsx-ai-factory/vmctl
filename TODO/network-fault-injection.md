# Managed-network fault injection

Status: planned

## Motivation

Distributed systems, controllers, BMC workflows, and DPU dataplanes need
repeatable failure tests. Explicit link disconnection and bounded network
impairment would let stacks exercise recovery without manual namespace access
or permanent host configuration.

## Scope

- Disconnect and reconnect one machine attachment without stopping the VM.
- Apply latency, jitter, loss, duplication, corruption, reordering, and rate
  limits at an explicitly selected owned attachment.
- Persist desired impairment only when requested; otherwise scope it to a
  foreground operation or named experiment.
- Inspect, clear, and reconcile impairment after restart or namespace loss.
- Integrate impairment identity with stack diagnostics and acceptance.
- Preserve ordinary bridge and cross-node MTU/ownership behavior.

## Non-goals

- Arbitrary host firewall or routing manipulation.
- Impairing unrelated host interfaces or physical underlays.
- Application-layer service mocks or guest process termination.
- Automatically choosing realistic failure parameters.
- Multi-link atomic fault transactions in the first implementation.

## Proposed CLI and data model

```sh
vm link disconnect node1:fabric
vm link connect node1:fabric
vm link impair node1:fabric --latency 50ms --loss 2% --duration 2m
vm link inspect node1:fabric
vm link clear node1:fabric
```

`LinkFault` records machine and attachment UUIDs, normalized parameters,
creation and optional expiry times, persistence mode, observed runtime identity,
and status. Disposable kernel qdisc/link state is never treated as authoritative
without matching owned identities.

## Implementation phases

1. Define attachment selectors, capability boundary, and ownership checks.
2. Implement idempotent disconnect/connect with reconciliation.
3. Add one-way latency and loss through a narrow traffic-control backend.
4. Add bounded duration, inspection, clearing, and crash recovery.
5. Expand impairment parameters only with deterministic tests and consumers.
6. Add controller, cross-node, and behavioral-DPU recovery scenarios.

## Verification strategy

- Parser and normalization boundaries for every duration, percentage, and rate.
- Exact traffic-control construction, rollback, foreign-qdisc refusal, recycled
  interface identity, expiry, cancellation, and namespace-loss tests.
- Disposable namespace latency/loss measurement with conservative tolerances.
- Live link-down recovery for a declared health probe and behavioral DPU path.
- Negative tests proving unrelated attachments and host interfaces are unchanged.

## Acceptance criteria

- Link state and impairments target exactly one owned attachment.
- Repeating connect, disconnect, impair, or clear is deterministic and safe.
- Expired or interrupted faults are reconciled without damaging foreign state.
- Diagnostics distinguish desired, observed, expired, and unavailable states.
- Recovery acceptance demonstrates a real consumer responding to the fault.

## Risks

- Traffic-control composition can overwrite foreign qdiscs or filters.
- Root/capability requirements can weaken the current privilege boundary.
- Timing-based tests can be flaky on loaded hosts.
- Persistent impairment can surprise later lab runs if state and kernel drift.

## Unresolved decisions

- Whether initial impairment uses `tc netem` through a command runner or a
  netlink implementation.
- Ingress shaping versus egress-only semantics for the first version.
- Whether faults belong in stack YAML, a separate experiment file, or CLI only.
- Whether duration expiry requires a foreground supervisor or lazy reconciliation.
- How impairment composes with cross-node VXLAN and guest-owned overlays.
