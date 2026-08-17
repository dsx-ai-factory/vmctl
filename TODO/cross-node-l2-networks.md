# Cross-node L2 network hardening

Status: in progress; single-network VXLAN-over-WireGuard dataplane is
implemented and two-host DHCP has been demonstrated, with failure, MTU, reboot,
and teardown acceptance remaining

## Motivation

A managed `vm` network is normally one flat Ethernet segment inside one host's
retained network namespace. Operators need to extend a selected network to one
peer host so DHCP, PXE, ARP, IPv6 neighbor discovery, non-IP protocols, and
guest-operated overlays work without guest changes. This intent should attach
to ordinary network records and must not require stack-specific schema.

## Scope

- Join exactly one local managed network to one remote managed network per
  network pair.
- Carry Ethernet frames through one owned VXLAN interface over the pair's
  authenticated WireGuard underlay.
- Derive segment UUID and VNI from the pair identity and collision-check the VNI
  against local active pair records.
- Require identical inner Ethernet MTUs before accepting a pair.
- Attach VXLAN directly to the selected managed bridge inside that network's
  isolated namespace.
- Flood broadcast, multicast, and unknown unicast only toward the single peer,
  while allowing ordinary bridge MAC learning locally.
- Observe missing, partial, conflicting, and ready runtime without conflating
  topology readiness with peer reachability or guest traffic.
- Refuse network deletion while pair state references it.
- Provide clean-host two-node DHCP, ping, reboot, reconcile, and removal
  acceptance entirely through the repository-built `vm` CLI.

## Non-goals

- Cross-node declarations in stack YAML.
- More than two endpoints in one Ethernet segment, EVPN, a dynamic mesh, or
  multicast VXLAN discovery.
- Raw unencrypted VXLAN over an arbitrary routed network.
- Managing guest IP addresses, selecting DHCP roles, or resolving duplicate
  guest address/service claims.
- Host VLANs, exported veth devices, guest-subnet routes, or a second host
  bridge as part of the dataplane.
- Automatic privileged repair during ordinary VM or stack lifecycle commands.
- Application-level health claims based only on kernel topology or WireGuard
  counters.

## Proposed CLI and data model

Cross-node intent is created by the network-pair exchange itself:

```sh
vm network pair offer --advertise HOST_A_IP:51820 fabric
vm network pair accept remote-fabric 'vmp2o:...'
vm network pair complete fabric 'vmp2r:...'
sudo vm network pair reconcile PAIR_ID
```

The offer carries the source network identity and MTU plus the derived segment
UUID, VNI, and VXLAN UDP port. The response carries the destination network
identity, display name, and MTU. Acceptance fails before keys or response state
are committed when MTUs disagree or local pair/VNI constraints fail.

Each `network_pair_segments` row records the local `network_id`, display name,
segment UUID, VNI, UDP port, and inner MTU. It is owned by exactly one
`network_pairs` row. A network foreign-key/dependency check prevents direct or
stack-driven deletion until the pair is removed.

Runtime realization follows this order:

```text
host route -> encrypted WireGuard UDP socket
                     |
             WireGuard interface in retained vm namespace
                     |
            pair-private IPv6 endpoint
                     |
             one owned VXLAN interface
                     |
          selected managed bridge -> VM TAPs
```

The current runtime classification is derived from the retained namespace,
ownership aliases, WireGuard peer, selected bridge, VXLAN interface, and bridge
membership. Handshake time and byte counters remain separate observations.

## Implementation phases

1. Harden MTU policy with explicit underlay guidance and large-packet tests for
   IPv4 and IPv6 host paths.
2. Expand observation tests for missing bridge/VXLAN/WireGuard objects, foreign
   aliases, detached VXLAN, missing peer configuration, and namespace access
   failures.
3. Make interrupted apply/removal recovery deterministic and preserve the
   original classified cause in structured diagnostics.
4. Exercise namespace loss and host reboot while VMs are stopped and running.
5. Run two-host acceptance for DHCP broadcast, ARP, unicast, large packets,
   peer loss, reconcile, stack-owned network teardown refusal, and bilateral
   removal.
6. Record accepted behavior in `docs/cross-node-networks.md` and
   `docs/implementation-status.md`, then remove completed plan material.

## Verification strategy

- Pair-service tests for same and different local network names, equal and
  unequal MTUs, deterministic segment/VNI generation, VNI collisions, and one
  pair per local network.
- State migration and round-trip tests for network foreign keys, segment rows,
  deletion dependencies, and legacy v1 records.
- Runtime command tests proving VXLAN uses only pair-private addresses, carries
  the expected VNI/port/MTU, bears the ownership alias, and attaches to the
  selected bridge.
- Observation tests that independently cover runtime state, latest handshake,
  observed endpoint, and transfer counters.
- Exact-output diagnostic tests for MTU mismatch, paired-network deletion,
  partial runtime, privilege requirements, and ownership conflicts.
- Two-host acceptance using only `build/bin/vm --state-dir .state` for builds,
  VM lifecycle, pairing, inspection, guest verification, and cleanup.

## Acceptance criteria

- Two independently created managed networks can become one encrypted flat L2
  segment without any stack pairing metadata.
- DHCP broadcast from a client VM crosses to the only server VM on the peer and
  the resulting client can exchange bidirectional traffic.
- The only cross-host L2 path is VXLAN over the managed WireGuard pair.
- No host VLAN, guest-subnet route, exported veth, or separately configured host
  bridge is required.
- Runtime status is `ready` only when the owned WireGuard interface, peer,
  VXLAN interface, selected bridge, and bridge membership are all observed.
- `configured`, `ready`, handshake time, counters, and guest traffic proof are
  never collapsed into one optimistic status.
- Reboot and partial loss leave durable intent intact and are repaired only by
  explicit reconcile.
- Removing pair runtime is ownership-safe, bilateral, and required before the
  local network can be deleted.
- Local-only networks and local traffic remain unaffected by peer loss.

## Risks

- Joining networks extends DHCP, ARP, IPv6 RA, broadcast, and spoofing failure
  domains to the peer.
- A malicious authenticated peer has L2 access despite encrypted transport.
- WireGuard plus VXLAN overhead can create size-dependent failures that small
  pings do not reveal.
- Namespace-anchor loss removes both underlay and VXLAN runtime at once.
- A copied state directory can duplicate pair keys, segment identity, network
  identity, and interface ownership claims.
- Host firewall or NAT policy can permit intermittent handshakes while dropping
  data traffic.

## Unresolved decisions

- Whether the default WireGuard MTU should continue to follow inner MTU plus
  worst-case VXLAN overhead or be capped by an explicitly discovered underlay
  path MTU.
- Whether large-packet acceptance should require IPv4, IPv6, or both underlays.
- Whether bridge STP should remain at the Linux default or be asserted
  explicitly for the structurally two-node topology.
- Whether a future multi-network transport should share one WireGuard underlay
  while keeping independent pair records, or introduce a separate tunnel model.
- Whether an opt-in dataplane probe belongs under `network pair inspect`, a new
  `network pair check`, or guest-focused acceptance only.
