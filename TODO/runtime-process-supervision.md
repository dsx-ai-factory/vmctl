<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Direct runtime process reconciliation

Status: in progress

Priority: HIGH

## Motivation

QEMU processes and network namespace anchors must outlive routine daemon
replacement without making systemd their runtime owner. PID files and command
line matching alone are not strong enough to distinguish a saved process from
a recycled PID, and an abruptly killed daemon can leave a short-lived command
worker behind.

VM needs an explicit direct-process contract: the daemon launches long-lived
runtimes, SQLite records their kernel identity, and a new daemon generation
reconciles saved intent against procfs before it controls or forgets a process.

## Scope

- Launch QEMU and each network namespace anchor directly, outside per-resource
  systemd scopes.
- Persist the PID, procfs start time, and host boot ID for every running VM and
  network anchor.
- Reconcile every registered state directory when the daemon starts, clearing
  proven-dead identities and backfilling live legacy records.
- Refuse to adopt, signal, or overwrite a live process whose strong identity
  does not match saved state.
- Record command workers in an owner-only runtime ledger and prune only workers
  proven to belong to the preceding daemon generation after an abrupt daemon
  exit.
- Preserve VM and anchor processes across daemon restart and uninstall, while
  stopping them on user-manager teardown or host reboot without automatic
  restart.
- Extend durable contracts and nested-L1 acceptance for these boundaries.

## Non-goals

- Per-machine or per-network systemd units, scopes, or restart policies.
- Keeping a network namespace alive with an in-daemon goroutine.
- Automatically restarting a VM or anchor after process failure, user-manager
  teardown, or host reboot.
- Blind procfs adoption or cleanup of processes not referenced by VM-owned
  state or a validated worker ledger.
- Making command workers durable across daemon replacement.
- Automatically enabling lingering or changing administrator login policy.

## Proposed CLI and data model

Ordinary machine, network, setup, and daemon commands remain unchanged. The
internal persisted runtime identity is:

```go
type ProcessIdentity struct {
    PID        int
    StartTime  uint64
    HostBootID string
}
```

Machine inspection exposes `pid`, `process_start_time`, and `host_boot_id`.
Network inspection exposes `namespace_pid`,
`namespace_process_start_time`, and `namespace_host_boot_id`. These additive
JSON fields are observations, not promises of process survival.

The daemon owns an owner-only worker ledger under `$XDG_RUNTIME_DIR/vm`. Each
entry also records the worker process group, executable, and daemon generation.
It is an internal recovery artifact rather than user-managed state.

## Implementation phases

1. Remove the transient-scope launch and teardown paths and make
   `vm-daemon.service` use `KillMode=process`.
2. Add procfs process identities to VM and network state, live observation,
   migrations, and compare-and-swap updates.
3. Add a startup reconciliation service under `internal/reconcile` that scans
   every registered state directory and reconciles machines and anchors.
4. Add the daemon-generation worker ledger and validated stale-worker pruning.
5. Update runtime contracts and the nested-L1 `release-install` case, then run
   the host-safe and live acceptance gates.

## Verification strategy

- Unit tests for procfs parsing, host-reboot and PID-reuse mismatches, missing
  processes, zombies, and incomplete saved identities.
- State migration, round-trip, and compare-and-swap tests for both machine and
  namespace identities.
- Reconciliation tests proving dead records are cleared, live legacy records
  are backfilled, and mismatched live processes are neither adopted nor
  signaled.
- Worker-ledger tests proving a validated previous-generation process group is
  pruned and a process without the ownership markers is preserved.
- Nested-L1 `release-install` acceptance proving daemon restart, abrupt daemon
  death, uninstall/reinstall, user-manager teardown, and host reboot behavior
  through the repository-built CLI.
- Normal tests, integration tests, race tests, vet, static analysis, build, and
  service-unit security review.

## Acceptance criteria

- Restarting or uninstalling vmd does not stop or duplicate a running VM or
  network anchor.
- A daemon starting after abrupt predecessor death prunes only strongly
  validated dangling command workers.
- Startup reconciliation visits every registered state directory and isolates
  a failure in one directory from the others.
- Runtime control requires PID, process start time, and host boot ID to match;
  identity conflicts never signal or adopt the observed process.
- Explicit VM or network teardown stops only the exact owned runtime and
  converges persisted state after interruption.
- With lingering enabled, runtimes survive ordinary logout. User-manager
  teardown and host reboot stop them, and later reconciliation does not start
  a VM automatically.
- `vm setup --uninstall` leaves VM state, storage, and surviving direct
  runtimes unchanged.

## Risks

- Procfs identity collection can race very short-lived processes and must
  classify absence without weakening ownership checks.
- `KillMode=process` means an abruptly killed daemon cannot rely on systemd to
  remove command workers; the ledger must remain fail-closed.
- A corrupted or unreadable state directory must not prevent the daemon from
  serving unrelated directories, but its warning must remain visible.
- Direct children remain in the user's systemd slice, so terminating that
  slice still ends them even though no per-resource units exist.

## Unresolved decisions

- Record the exact candidate revision for the passing standard nested-L1 run
  `direct-runtime-20260826-01`, then accept this work and transfer it out of the
  roadmap. The run exercised Ubuntu 22.04 and the updated `release-install`
  case, but its checkout provenance reported `revision: unknown`; the earlier
  systemd-249 result covered the superseded transient-scope design and is not
  evidence for this direct-runtime contract.
