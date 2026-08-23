<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Independent runtime process supervision

Status: proposed

Priority: HIGH

## Motivation

The accepted user daemon uses `KillMode=process`, allowing detached QEMU and
network-anchor children to survive an ordinary vmd restart. They still share
the user-service cgroup and can be stopped when the user manager or user slice
is torn down. Process identity and restart policy also remain split between
SQLite and ad hoc PID observation.

VM needs an explicit supervision contract for each long-lived guest and
network anchor before it promises survival across logout, daemon replacement,
or host reboot.

## Scope

- Select a per-machine and per-network user service/scope layout with stable,
  collision-safe unit identity.
- Launch QEMU and namespace anchors below those units without granting root or
  broadening the existing network-administration boundary.
- Persist only the identifiers needed to reconcile the selected supervisor
  with SQLite intent and direct process/QMP observation.
- Define behavior for vmd restart, unit restart, logout, user-manager teardown,
  lingering enabled/disabled, host reboot, explicit VM stop, and uninstall.
- Bound orphan detection and cleanup without signaling recycled PIDs or
  adopting unrelated units.
- Extend setup, doctor, inspection, diagnostics, and automated acceptance for
  the chosen user-manager contract.

## Non-goals

- Automatically enabling lingering or changing administrator login policy.
- Turning vmd into a root or multi-user system daemon.
- Replacing direct QEMU/QMP with libvirt.
- Automatically restarting a guest whose own QEMU process crashes unless a
  separate policy explicitly defines that behavior.
- Supervising short-lived command workers, builds, shells, or probe waits as
  durable runtime resources.

## Proposed CLI and data model

Ordinary machine and network commands remain unchanged. Inspection may expose
the supervisor unit and state; setup continues to report lingering rather than
changing it.

```go
type RuntimeSupervisor struct {
    UnitName   string
    Kind       string
    ResourceID string
    BootID     string
}
```

The preferred implementation is a narrowly owned transient user service per
machine and per network anchor. A scope is acceptable only if it provides the
same restart, ownership, collection, and reconciliation guarantees. Unit names
must derive from immutable UUIDs, never mutable machine or network names.

## Implementation phases

1. Decide transient service versus scope semantics and document the logout,
   lingering, daemon-restart, and reboot matrix.
2. Add a semantic systemd client boundary for create, stop, inspect, and
   remove operations with deterministic dry behavior.
3. Move QEMU launch and network-anchor creation behind the selected units and
   persist/reconcile stable supervisor identity.
4. Add orphan, stale-unit, recycled-process, partial-start, and uninstall
   recovery with exact diagnostics.
5. Run repository-built user-service acceptance with lingering both disabled
   and enabled, document the durable contract, and remove this TODO.

## Verification strategy

- Exact unit-property and argument tests inside the systemd client.
- Dry integration for launch, stop, daemon restart, stale SQLite, stale unit,
  partial start, and cleanup failure.
- Tests proving user-controlled names cannot alter unit identity or properties.
- Repository-built acceptance for vmd restart, logout, user-manager restart,
  host reboot with lingering, explicit teardown, and later reconciliation.
- Normal tests, race tests, vet, build, and service-unit security review.

## Acceptance criteria

- Restarting vmd does not stop or duplicate a running VM or network anchor.
- With the documented lingering policy enabled, accepted runtimes survive
  logout and return after host reboot according to the selected unit policy.
- With lingering disabled, setup and doctor describe the limitation without
  changing policy or promising survival.
- Explicit VM/network teardown stops only the exact owned unit and converges
  SQLite and runtime state after interruption.
- `vm setup --uninstall` has a documented, tested effect on independently
  supervised runtimes and never deletes VM state or storage implicitly.

## Risks

- Transient user units add systemd version and D-Bus compatibility surfaces.
- Restart policies can unintentionally resurrect a VM the user meant to stop.
- Unit garbage collection can race SQLite updates or hide a terminal process
  failure.
- Lingering changes the host's resource and security posture and must remain an
  administrator decision.

## Unresolved decisions

- Transient service versus scope and the minimum supported systemd version.
- Whether units restart only across host boot or also after unexpected QEMU or
  anchor failure.
- How `vm setup --uninstall` treats active runtime units.
- Which acceptance tier owns logout and full host-reboot evidence.

