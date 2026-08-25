<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Managed network links to existing L2 interfaces

Status: proposed

Priority: HIGH

## Motivation

`vm network export` deliberately stops at one stable veth in the caller's
network namespace. Connecting that export to a Multus veth or another existing
Ethernet interface currently requires the operator to create and reconcile a
Linux bridge with raw `ip link` commands. That exposes an implementation detail,
duplicates ownership and recovery logic in entrypoints, and makes safe retries
harder than the intended operation: connect one managed VM network to one
existing L2 interface.

VM needs an imperative network-link resource that composes the accepted export
with a VM-owned internal bridge while leaving the external interface intact.

## Scope

- Add create, list, inspect, reconcile, and remove operations for a managed
  network link.
- Connect one existing managed network to one existing Ethernet-compatible
  interface in the current network namespace.
- Reuse the network's stable export and create a stable, VM-owned internal
  Linux bridge derived from immutable link identity.
- Attach exactly the export host interface and selected external interface to
  that bridge.
- Persist desired identity, external-interface name, generated bridge name,
  MTU, ownership, and operation state for deterministic recovery.
- Validate interface existence, type, MTU, current master, address/route
  conflicts, duplicate use, and required `CAP_NET_ADMIN` before mutation.
- Reconcile a missing export or bridge after pod or network-namespace
  recreation when an interface with the declared name reappears.
- Mark VM-owned kernel objects with ownership aliases and remove only objects
  whose identity is proven.
- Return structured diagnostics that distinguish missing dependencies,
  privilege failure, ownership conflict, protocol failure, and partial setup.

## Non-goals

- Knowing about Kubernetes, Multus, CNI annotations, NetworkPolicy, pods, or
  namespaces as product-level resources.
- Creating, moving, renaming, deleting, addressing, or routing the selected
  external interface.
- Configuring VLANs, bonds, OVS, NAT, DHCP, PXE, or guest addresses.
- Connecting one managed network to several external interfaces in the first
  delivery.
- Connecting several managed networks to one external interface or bridge.
- Replacing cross-host `vm network pair` or dynamic guest NIC attachment.
- Automatically adopting an existing imperative export, Linux bridge, or
  interface master relationship that VM cannot prove it owns.

## Proposed CLI and data model

The imperative surface is:

```sh
vm network link create --interface admin-uplink bmc-admin
vm network link list
vm network link inspect bmc-admin
vm network link reconcile bmc-admin
vm network link remove bmc-admin
```

Targets may resolve by link ID or managed-network name where the result is
unambiguous. A repeated create with the exact saved network and interface may
converge idempotently; a different interface conflicts rather than silently
rewiring an L2 domain. Reconcile repairs only saved desired intent. Remove
detaches but never deletes the selected external interface.

The leading durable model is:

```go
type NetworkLink struct {
    ID                string
    NetworkID         string
    ExternalInterface string
    Bridge            string
    MTU               int
    OwnerStack        string
    DesiredState      string
    OperationState    string
    CreatedAt         time.Time
    UpdatedAt         time.Time
}
```

`OwnerStack` is empty for imperative links and reserved for the separately
approved stack-format integration. One network may have at most one link
because a managed network currently has at most one export. One live external
interface may belong to at most one VM link.

The generated bridge is a private implementation object. Its name derives from
the immutable link ID, not the user-provided interface or network name. The
bridge and export use the managed network's MTU. The target interface must be
unnumbered, have no default route, and have no existing master unless that
master is the exact VM-owned bridge saved for this link.

## Implementation phases

1. Approve the CLI spelling, exact external-interface preconditions, ownership
   aliases, idempotency, and partial-operation states.
2. Add durable link state and migration with uniqueness and ownership
   invariants, leaving all existing exports unchanged.
3. Add typed Linux interface and bridge observations and mutations through the
   existing `internal/clients/ip` provider boundary.
4. Implement create and remove as compensated operations over export, bridge,
   membership, and durable-state effects.
5. Implement observation and reconciliation for missing, partial, conflicting,
   and recreated network namespaces.
6. Add CLI rendering, JSON output, completion, exact diagnostics, and durable
   documentation.
7. Run live namespace acceptance with several source MAC addresses crossing one
   linked veth in both directions.

## Verification strategy

- Parser and exact-output tests for every command, option, target form, and
  diagnostic.
- State migration, uniqueness, owner, and transaction rollback tests.
- Typed IP-client tests for bridge creation, aliasing, membership, observation,
  detachment, and refusal to delete an unowned object.
- Fault injection before and after export creation, bridge creation, each
  membership change, and every SQLite update, followed by retry.
- Tests for missing target, wrong type, incorrect MTU, existing master, L3
  configuration, target-name reuse, missing capability, and conflicting
  imperative export.
- Disposable-network-namespace acceptance proving DHCP-sized broadcasts,
  replies, unknown unicast, and several guest source MACs cross the link.
- Recovery acceptance that replaces the outer network namespace, recreates the
  external interface with the same name, and converges without changing link
  identity.
- Normal tests, recovery tests, race tests, vet, build, and license validation.

## Acceptance criteria

- An operator can connect a managed network to an existing unnumbered L2
  interface without issuing raw bridge or veth commands.
- The link uses the existing stable network export and a VM-owned internal
  bridge whose identity survives runtime loss.
- Several guest MAC addresses cross one linked external interface in both
  directions.
- Repeated create/reconcile cannot duplicate exports, bridges, or memberships.
- A missing or conflicting target never causes VM to delete, rename, move, or
  reconfigure that target speculatively.
- Removal deletes only VM-owned bridge and export effects and preserves the
  external interface.
- Every provider failure is classified at its boundary, retains its cause, and
  is rendered exactly once with actionable context when one exists.

## Risks

- Interface names are stable only by operator convention and may identify an
  unrelated object after pod or namespace replacement.
- Linux bridge membership and MTU changes can affect live traffic before a
  later persistence failure is observed.
- Address and route detection must cover IPv4 and IPv6 without treating benign
  kernel state as authorization to rewrite it.
- A capability-bearing daemon can broaden the current export privilege boundary
  unless link mutations are narrowly scoped and ordinary workers drop unused
  capabilities.
- Reusing the export state machine without a compound operation protocol can
  leave ambiguous ownership after interruption.

## Unresolved decisions

- Whether the command is `link create` or an idempotent `link ensure` and what
  identical repeated creation prints.
- Which external interface types are initially accepted and whether an existing
  Linux bridge may be selected directly.
- Whether IPv6 link-local addresses are rejected, disabled, or ignored on a
  transit interface.
- The exact alias format and durable operation phases for the generated bridge.
- Whether capability-bearing `stack serve` instances isolate link privileges
  from unrelated daemon command workers.
- Whether an imperative link may coexist with a network pair or any future
  multi-export capability.

