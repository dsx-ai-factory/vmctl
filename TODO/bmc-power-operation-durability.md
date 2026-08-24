<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Crash-safe BMC power operations

Status: in progress

Priority: HIGH

## Motivation

The accepted vmd broker authorizes bmc-mock-compatible requests by observed
peer CID and a durable UUID binding, but restart and power-cycle remain
multi-effect operations without a durable request identity or recovery phase.
A daemon or host failure after stopping a target but before starting it can
leave the caller unable to tell whether retry is safe.

## Scope

- Give mutating guest power requests a versioned request ID and bounded replay
  contract while retaining the deployed compatibility protocol.
- Persist operation action, target, phase, observed boot identity, timestamps,
  and terminal result without storing request payloads or secrets.
- Make power on, shutdown, force off, graceful/forced restart, power cycle, and
  AC power cycle converge after daemon interruption at each effect boundary.
- Retain the shared per-target lifecycle exclusion across the BMC lane and
  ordinary daemon workers while adding durable phase recovery.
- Reconcile saved machine state with QEMU observation before resuming or
  declaring a terminal result.
- Keep incomplete and retained operations inspectable and included in automatic
  SQLite migration rollback points.
- Run the NICo host/DPU Redfish matrix after BMC recreation and daemon restart.

## Non-goals

- Reworking the accepted Unix command transport, user-unit setup, lingering
  reporting, CID authorization, or `power_target` binding model.
- Letting a guest select a target, state directory, machine UUID, or arbitrary
  daemon command.
- Providing distributed consensus, cross-host HA, or exactly-once execution
  across loss of all local state.
- Solving QEMU and network-process supervision; that is tracked separately.

## Proposed CLI and data model

No new ordinary lifecycle command is required. A versioned guest request adds
an opaque request ID; the compatibility request without one remains supported
with at-most-one-connection semantics but cannot promise replay recovery.

```go
type PowerOperation struct {
    ID              string
    RequestID       string
    BMCMachineID    string
    TargetMachineID string
    Action          string
    Phase           string
    InitialBootID   string
    ResultState     string
    StartedAt       time.Time
    UpdatedAt       time.Time
    FinishedAt      *time.Time
}
```

Operation phases must describe observed facts and the next safe effect, not
merely which function was entered. A repeated `(BMC machine, request ID)`
returns the retained result or resumes the same operation; it never retargets.

## Implementation phases

1. Define protocol version negotiation, request-ID uniqueness, retention, and
   the action-specific recovery state machines.
2. Add the operation migration, store invariants, restrictive machine-deletion
   behavior, inspection, pruning, and migration-rollback contract.
3. Add phase-aware broker execution with pre/post-effect observation on top of
   the shared per-target lifecycle exclusion.
4. Exercise interruption, duplicate delivery, concurrent CLI/BMC requests,
   daemon restart, and malformed protocol cases with dry clients.
5. Run the full repository-built NICo Redfish matrix, document the accepted
   recovery contract, and remove this TODO.

## Verification strategy

- Migration and transaction tests for uniqueness, phase transitions,
  retention, restrictive deletion, and concurrent claims.
- A fault matrix before and after stop, kill, start, observation, and every
  phase write, followed by duplicate request replay.
- Concurrency tests proving different targets can progress while one target's
  lifecycle effects remain serialized across request lanes.
- Exact diagnostics for unsupported versions, conflicting request IDs,
  incomplete observation, stale bindings, and retained terminal failures.
- Repository-built live acceptance covering off/on, graceful and force
  restart, power cycles, BMC recreation, vmd restart, and wrong-CID denial.

## Acceptance criteria

- Retrying a versioned request after interruption converges or returns one
  explicit inspectable terminal failure; it never blindly repeats a completed
  destructive phase.
- Conflicting lifecycle requests for one target have deterministic ordering,
  while unrelated targets and long-running CLI work do not starve the broker.
- A daemon restart can resume incomplete operations from SQLite and current
  runtime observation.
- Compatibility clients continue to work without gaining stronger replay
  guarantees than the old protocol can represent.
- Inspection, automatic migration rollback points, diagnostics, and live NICo
  evidence cover retained operation state.

## Risks

- Direct-QEMU observation has unavoidable races around process replacement and
  QMP disappearance.
- A phase model that records intent instead of observed effects can duplicate
  stop/start actions after a crash.
- Unbounded result retention can grow SQLite indefinitely or expose operational
  history beyond its useful lifetime.
- Protocol skew between bmc-mock guests and vmd must fail closed without
  breaking the compatibility lane.

## Unresolved decisions

- Request-ID format, replay window, and terminal-result retention period.
- Exact recovery phases for graceful shutdown timeout and start failure after
  a completed stop.
- Whether operation inspection needs a public CLI in the first delivery.
- Whether CID plus durable binding remains sufficient or a later protocol also
  authenticates a per-BMC challenge.
