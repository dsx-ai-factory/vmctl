# Network pairing hardening

Status: in progress; stack-independent single-network pairing and typed
pair-service observation are implemented, with clean-host acceptance, reboot
recovery, and kernel observation hardening pending

## Motivation

Two managed networks on different Linux hosts need an authenticated encrypted
transport before they can share Ethernet traffic. That relationship belongs to
the network identities selected by the operator, not to stack files or stack
deployment identities. Saved configuration must also be distinguishable from
realized kernel state and observed peer activity so the CLI never implies that
guest traffic works merely because tokens were exchanged.

## Scope

- Pair exactly one local managed network with one remote managed network.
- Select the local network by name or ID at offer, accept, and complete time.
- Keep stack YAML free of pairing-specific segment UUID, VNI, and endpoint
  fields; stack ownership neither grants nor prevents pairing.
- Exchange network identity, name, MTU, pair identity, public keys, endpoint,
  derived segment identity, and derived VNI through versioned v2 tokens.
- Persist private keys in owner-only files and exclude them from tokens,
  diagnostics, JSON, command arguments, and debug artifacts.
- Retain the selected network's isolated namespace when no VM is running and
  reuse that same canonical anchor for later VM startup.
- Separate offline exchange state, last apply transaction, current runtime
  observation, last handshake, and byte counters.
- Reject mismatched MTUs, duplicate local pair membership, pair-private address
  collisions, and local VNI collisions before runtime changes.
- Preserve inspection and bilateral removal for legacy v1 stack-pair records,
  while requiring a new v2 exchange before they can be reconciled.
- Harden reboot, interruption, endpoint validation, and partial-runtime repair.

## Non-goals

- Pairing multiple networks through one pair record.
- Three or more hosts, dynamic membership, or a general mesh protocol.
- STUN, TURN, UDP hole punching, relays, hosted coordination, or automatic DNS
  endpoint refresh.
- SSHing to or automatically mutating the peer.
- Importing an operator-managed WireGuard interface.
- Advertising host or guest subnets through WireGuard.
- Treating a token or fingerprint as proof of a human or organization identity.
- Treating runtime readiness, a WireGuard handshake, or byte counters as an
  application-level guest traffic check.

## Proposed CLI and data model

The durable CLI remains a three-step offline exchange:

```sh
# host A
vm network pair offer --advertise HOST_A_IP:51820 lab

# host B
vm network pair accept --persistent-keepalive 25s lab 'vmp2o:...'

# host A
vm network pair complete lab 'vmp2r:...'
```

Each step resolves only the named local network. Tokens carry remote public
material and bind the response to the exact offer. Segment UUID and VNI are
derived from the pair UUID; a local collision aborts the operation rather than
silently choosing a conflicting dataplane identity.

Operational commands remain pair-oriented:

```sh
vm network pair list
vm network pair inspect PAIR_ID
vm network pair hint PAIR_ID
sudo vm network pair reconcile PAIR_ID
sudo vm network pair remove PAIR_ID
```

The intended persisted model is:

```text
network_pairs
  id
  protocol_version              1 (legacy) | 2 (network pair)
  local_network_id             local networks foreign key, unique
  remote_network_id
  remote_network_name
  role                         offerer | responder
  private_key_path
  public_key / remote_public_key
  local_address / remote_address
  listen and advertised/remote endpoint settings
  wireguard_mtu / interface_name / namespace_pid
  exchange_state               offer-pending | configured
  apply_state                  not-applied | applying | applied
  offer_digest
  created_at / updated_at

network_pair_segments
  pair_id                      network_pairs foreign key
  network_id                   local networks foreign key
  network_name
  segment_id / vni / udp_port / mtu
```

`exchange_state=configured` means only that peer public configuration is
complete. `apply_state` records the last transaction and can be stale after
reboot. `list` and `inspect` must obtain a fresh runtime classification of
`absent`, `partial`, `ready`, or `unknown` and report the latest WireGuard
handshake independently.

Network deletion, including stack teardown, must refuse while the local network
is referenced by a pair and provide the exact pair-removal command.

## Implementation phases

1. Complete migration tests from v1 stack-pair rows, including empty and
   multi-segment legacy records, without losing inspection or removal.
2. Harden runtime observation for absent tools, namespace permission changes,
   foreign aliases, partial bridges, missing peers, and malformed `wg` output.
3. Add an explicit operation journal or equivalent rollback contract for
   interrupted apply and removal.
4. Reject unusable advertised endpoints while retaining private routed-LAN and
   port-forward workflows.
5. Exercise reboot/reconcile, concurrent commands, and bilateral removal on two
   clean physical hosts.
6. Transfer accepted lasting behavior to durable docs and reduce this plan to
   unresolved follow-on work.

## Verification strategy

- Token round trips, strict decoding, v1 rejection guidance, response binding,
  fingerprint stability, payload limits, and private-key redaction.
- Service tests for same/different network names, MTU agreement, local network
  reuse, identity collisions, VNI collisions, idempotent retries, and stale
  responses.
- Migration tests from empty, pending, configured, zero-segment, single-segment,
  and multi-segment v1 records.
- Exact-output CLI tests showing `configured` separately from runtime and
  handshake state, including absent and unknown observations, plus repair-hint
  commands for each classification.
- Runtime command tests for ownership aliases, WireGuard configuration, VXLAN
  attachment, namespace retention, observation parsing, and safe removal.
- Two-host acceptance proving handshake, DHCP, bidirectional guest traffic,
  reboot drift, explicit reconcile, and bilateral cleanup.

## Acceptance criteria

- Pairing requires no stack file or stack identity and accepts a normal network
  name such as `lab` at every exchange step.
- No command or JSON field labels a completed token exchange as `paired` or
  implies guest connectivity from saved state alone.
- A configured pair with missing runtime is shown as `configured` plus
  `runtime=absent`, not ready.
- A ready runtime, last handshake, and counters are independently inspectable;
  guest traffic still requires an explicit guest-side acceptance check.
- Pair state and private keys survive reboot without claiming kernel runtime
  survived; explicit reconcile restores only owned resources.
- A network cannot belong to two pairs or be deleted before its pair is removed.
- Legacy state remains safely inspectable and removable without accepting v1
  tokens into the v2 workflow.

## Risks

- Namespace ownership and `nsenter` permission behavior can make observation
  unavailable to an unprivileged caller even when traffic is healthy.
- WireGuard handshakes and counters do not prove DHCP, addressing, or service
  correctness.
- A copied state directory can duplicate keys and network identities.
- Layered WireGuard/VXLAN MTUs can pass small packets while dropping larger
  frames.
- Bilateral removal can leave asymmetric state when only one host is cleaned.

## Unresolved decisions

- Whether inspection should provide an explicit opt-in pair-private ping that
  remains separate from ordinary status.
- Whether endpoint and MTU changes require a new pair or a signed update token.
- Whether to add pair-private IPv4 alongside the deterministic IPv6 `/127`.
- Whether legacy multi-network v1 pairs should be splittable automatically or
  remain remove-only.
- Which underlay MTU probes can be performed safely without bypassing the `vm`
  CLI or claiming more than they establish.
