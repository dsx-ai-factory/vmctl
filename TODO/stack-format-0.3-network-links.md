<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Stack format 0.3 managed network links

Status: proposed

Priority: HIGH

## Motivation

The managed-network-link command provides the necessary imperative resource,
but containerized stacks should not need a separate bootstrap script to create
those links before their guests start. A stack must be able to declare that one
owned VM network connects to one existing L2 interface and converge that link
before starting any machine attached to the network.

The current strict 0.2 grammar has no field for this intent and rejects unknown
fields. The addition should therefore use an explicit 0.3 format rather than
silently giving 0.2 two different grammars.

## Scope

- Add explicit stack format `0.3` while retaining 0.1, omitted legacy 0.1, and
  0.2 unchanged throughout their compatibility windows.
- Add one optional `link` mapping beneath an owned network.
- Resolve the link's `interface` as an existing interface name in the runtime
  process's current network namespace.
- Preflight every declared interface, MTU, ownership, duplicate, and capability
  requirement before starting any VM.
- Create owned networks, converge their links, and only then create or start
  dependent machines.
- Persist stack ownership of each declarative link and reject silent adoption
  of an existing imperative or foreign-stack link.
- Detect removal or change of immutable link intent and require deliberate
  stack teardown before rewiring.
- Remove stack-owned links before their networks during `stack down`.
- Keep parser, normalized output, validation, state, documentation, examples,
  completion, diagnostics, and tests aligned with the approved schema.

## Non-goals

- Adding Kubernetes, Multus, pod, namespace, CNI, or NetworkAttachmentDefinition
  fields to stack YAML.
- Creating the declared external interface or assigning it an address, route,
  VLAN, or CNI configuration.
- Supporting `link` on `external: true` networks in the first delivery.
- Allowing several links per network or several networks per external
  interface.
- Automatically converting existing 0.1 or 0.2 files to 0.3.
- Automatically adopting an imperative link or transferring link ownership
  between stacks.
- Adding stack placement, distributed control, or cross-host synchronization.

## Proposed CLI and data model

The exact proposed YAML addition is:

```yaml
version: "0.3"
name: nico-local

networks:
  bmc-admin:
    mtu: 1500
    link:
      interface: admin-uplink

  fabric:
    mtu: 1500
    link:
      interface: fabric-uplink

  host-link-1:
    mtu: 1500
```

Affected fields and locations:

- root `version` accepts the new quoted value `"0.3"`;
- `networks.<local-name>.link` is an optional mapping in format 0.3 only; and
- `networks.<local-name>.link.interface` is one required, non-empty Linux
  interface name when `link` is present.

No default link exists. Omitting `link` preserves an isolated managed network.
The mapping is rejected when the same network declares `external: true`.
Duplicate interface names across network links are rejected during state-free
validation because they would merge independent L2 domains.

`vm stack validate` checks grammar, name shape, local duplication, and the
owned-network restriction without reading state or live interfaces. `vm stack
config` emits the explicit 0.3 marker and normalized link mapping. `stack up`
performs live preflight and uses the network-link application service; it does
not invoke shell commands or duplicate provider behavior.

The link's saved `OwnerStack` must match the stack's stable ownership identity.
An existing owned network without the requested link, a different interface,
or a removed previously saved link is immutable network drift and fails with a
`stack down` recovery instruction.

Compatibility and migration behavior:

- existing 0.1, unversioned 0.1, and 0.2 files retain their exact grammar and
  behavior;
- no file is rewritten or upgraded automatically;
- an older binary rejects 0.3 before opening state, as it does any unsupported
  version;
- the state migration introduced with network links represents existing state
  as having no link and changes no current export or runtime identity;
- adding a link to an already-created stack network requires `stack down` and a
  subsequent 0.3 `stack up`; and
- an existing imperative export or link is not adopted automatically and must
  be explicitly removed before the declarative stack can own the link.

## Implementation phases

1. Obtain explicit author approval for the exact 0.3 YAML shape, defaults,
   restrictions, and compatibility behavior above.
2. Extend version dispatch and strict decoding while proving 0.1 and 0.2
   normalized output and rejection behavior remain byte-for-byte compatible.
3. Add typed link configuration, source validation, normalized rendering, and
   stack-network drift comparison.
4. Add stack ownership to the network-link service and preflight all requested
   live targets before mutation.
5. Converge links between owned-network creation and machine creation, with
   compensation and retry behavior for every interruption point.
6. Remove links in reverse dependency order during stack down and preserve all
   external interfaces.
7. Add documentation, one focused example, CLI diagnostics, and containerized
   L2 acceptance before moving the lasting contract into `docs/`.

## Verification strategy

- Strict parser tests for 0.3, unknown fields, missing/blank interface, duplicate
  targets, `external: true`, anchors, aliases, and additional documents.
- Compatibility tests proving every accepted 0.1 and 0.2 fixture normalizes and
  behaves unchanged.
- Exact normalized-output tests for the complete 0.3 shape and omitted-link
  defaults.
- State migration and stack-ownership tests for new, existing, imperative, and
  foreign links.
- Stack ordering tests proving all targets are preflighted, networks are created,
  links converge, and only then machines start.
- Failure injection around network creation, export, bridge creation,
  membership, ownership persistence, machine start, and reverse cleanup.
- Exact diagnostics for unavailable interface, capability failure, conflict,
  immutable drift, partial link, and stack-down cleanup failure.
- Live acceptance with two linked shared networks and one isolated private
  network, proving the first guest DHCP frame can cross the prepared path.
- Normal tests, recovery tests, race tests, vet, build, stack validation, and
  license validation.

## Acceptance criteria

- A 0.3 stack connects an owned managed network to one existing L2 interface
  without an operator issuing raw bridge or veth commands.
- Every declared link is ready before any dependent guest starts.
- Private networks without `link` retain current isolated behavior.
- Stack down removes only stack-owned link and network objects and never deletes
  or reconfigures the external interface.
- Repeated unchanged stack up is idempotent and repairs missing runtime without
  changing link identity.
- Existing 0.1 and 0.2 files, state, exports, and runtime behavior remain
  compatible and are never silently upgraded.
- Changed or removed link intent fails deterministically rather than silently
  merging, moving, or disconnecting an L2 domain.

## Risks

- Adding a format for one field creates long-term compatibility cost and must
  remain narrower than a Kubernetes-specific deployment schema.
- An interface name can be reused for an unrelated CNI object after pod
  recreation unless live validation proves the expected shape.
- Link convergence adds privileged effects to stack ordering and can leave a
  network created even when later machine creation fails.
- Treating link configuration as mutable would risk moving live guest traffic
  between broadcast domains.
- Future external-network support depends on unresolved shared stack reference
  ownership and cannot be inferred from the initial owned-network model.

## Unresolved decisions

- Explicit approval of the exact `version: "0.3"` and
  `networks.<name>.link.interface` shape.
- Whether interface names need stricter syntax than the Linux length and
  non-empty constraints.
- Whether adding or removing a link from an existing stopped stack can ever be
  reconciled without full `stack down`.
- Whether normalized 0.3 output should expose the generated bridge identity or
  keep it entirely runtime-only.
- How future shared-network references authorize one stack to own a link on an
  external network.

