<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Runtime NIC reconciliation and live acceptance

Status: in progress

Priority: HIGH

## Motivation

The accepted dynamic-attachment contract already covers stable slots, Q35
root ports, live QMP attach, restart-based detach, and narrow stack membership
reconciliation. An interrupted or ambiguous attach can still leave a saved
`prepared` NIC whose exact QEMU and TAP effects are unknown. Today the safe
recovery is a full stop/start.

VM should converge that state explicitly when observation can prove which
netdev, device, and TAP effects exist. The supported x86_64/Q35 path also needs
one repository-built live guest acceptance run before its device-discovery and
traffic claims are treated as accepted evidence.

## Scope

- Observe a managed NIC's QEMU netdev and device identity through typed QMP.
- Compare desired NIC intent, persisted runtime phase, QEMU observation, TAP
  observation, and current boot identity before changing anything.
- Finish a partially completed attach, remove an unreferenced partial effect,
  or return a deterministic restart-required diagnostic when live convergence
  is not safe.
- Make repeated reconciliation idempotent across interruption at every QMP,
  TAP, and SQLite boundary.
- Expose machine-scoped reconciliation through the existing network recovery
  surface or a narrowly named subcommand.
- Run live x86_64/Q35 acceptance through `vm --state-dir .state` for
  attach, guest discovery and traffic, restart-based detach, and retry.

## Non-goals

- Expanding live attach to aarch64, custom machine types, or arbitrary NIC
  models without separate evidence.
- Live PCI hot-unplug or detach without guest restart.
- Configuring guest addresses, routes, DHCP, interface names, or link state.
- Reconstructing arbitrary QEMU devices that do not use VM-owned IDs.
- Replacing the accepted whole-machine stop/start fallback when observation is
  ambiguous.

## Proposed CLI and data model

Prefer extending the existing recovery command without changing ordinary
attach/detach syntax:

```sh
vm network reconcile --machine <machine>
```

The command remains idempotent. Omitting `--machine` retains existing network
runtime reconciliation. A different machine-scoped spelling is acceptable if
it avoids overloading that command more clearly.

Use the existing desired `MachineNIC`, runtime `RuntimeNIC`, stable device and
netdev IDs, slot, phase, and runtime boot ID. Add persisted operation identity
only if QMP observation plus the boot ID cannot distinguish a retry from a
replacement runtime. Provider observations remain typed client values rather
than durable QMP payloads.

## Implementation phases

1. Select the machine-scoped CLI spelling and define the exact QMP/TAP
   observation matrix for `prepared`, `attached`, absent, and contradictory
   states.
2. Add typed QEMU observation and cleanup operations with exact protocol and
   partial-effect tests.
3. Implement lifecycle reconciliation with boot-ID and transaction rechecks,
   compensation, deterministic diagnostics, and interruption tests.
4. Run the supported live guest matrix, record durable evidence in
   `docs/dynamic-network-attachments.md`, and remove this TODO.

## Verification strategy

- Table tests for every desired/runtime/QEMU/TAP state combination.
- QMP tests for missing netdev, missing device, duplicate IDs, disconnect,
  protocol rejection, and ambiguous success.
- Fault injection before and after every external and SQLite effect followed
  by retry and convergence assertions.
- Exact CLI diagnostics for unsupported topology, replaced boot, ambiguous
  state, cleanup failure, and required restart.
- Repository-built live acceptance that attaches a second NIC, verifies its
  MAC and Ethernet traffic inside the guest, detaches with one restart, and
  proves the removed NIC and TAP are absent.
- Normal tests, race tests, vet, and build verification.

## Acceptance criteria

- A saved `prepared` NIC converges without duplicate QEMU devices or leaked
  TAPs whenever observation proves a safe live action.
- Contradictory or unprovable state never triggers a guessed mutation and gives
  a precise stop/start recovery action.
- Reconciliation interrupted at any phase is safely repeatable.
- Existing attach, detach, stack reconciliation, egress, publications, probes,
  exports, and pairs retain their accepted behavior.
- Live evidence covers guest discovery and traffic only for the documented
  x86_64/Q35/default-virtio configuration.

## Risks

- QMP can expose a netdev and device separately, so cleanup ordering may make a
  partial state worse if identity checks are incomplete.
- A recycled PID, stale socket, or replacement boot can make an observation
  refer to the wrong runtime without boot-ID revalidation.
- Compound NIC model properties can collide with VM-owned QMP identifiers.
- Live guest discovery is image- and kernel-dependent even after QEMU accepts
  the device.

## Unresolved decisions

- Whether machine-scoped recovery extends `vm network reconcile` or gets a
  dedicated attachment command.
- Which QMP query is the minimum stable observation contract across supported
  QEMU versions.
- Whether safe cleanup of a netdev-only or device-only partial effect is in the
  first delivery or initially requires stop/start.
- Which maintained guest image records the live acceptance evidence.
