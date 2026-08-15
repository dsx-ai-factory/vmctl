# Pair stack deployments over WireGuard

Status: in progress; core two-host identity exchange and runtime accepted, with
observation, reboot, interruption, and lifecycle hardening remaining

## Motivation

Two stack deployments need a durable notion of peer identity before they can
share networks safely. Raw endpoint lists are not enough: the hosts must
exchange cryptographic identities, agree which stack deployments are being
connected, retain keys across reboot, diagnose asymmetric configuration, and
remove the relationship without touching unrelated host VPN state.

`vm network pair` should establish one encrypted WireGuard underlay between
exactly two stack deployments. Later features, beginning with cross-node VXLAN,
can carry multiple independent services over that pair without building a new
VPN for every network.

## Recommended architecture

Each pair owns one WireGuard interface per host. `vm` creates the interface in
the initial host network namespace, where WireGuard creates its encrypted UDP
socket, and moves the interface into the shared `vm` network namespace. The
socket remains in its birthplace host namespace, while the decrypted
point-to-point IP interface becomes available beside the managed VM bridges:

```text
initial host namespace                 vm network namespace

physical routing -- encrypted UDP socket ══ moved WireGuard interface
                                                   |
                                           pair-private L3 address
                                                   |
                                      future VXLAN devices and services
```

This uses the host's ordinary routing for ciphertext without exposing a
decrypted WireGuard interface in the host namespace. It also avoids a helper
binary, VPN daemon, exported veth, or second host bridge. Creating the
host-born interface and moving it requires explicit host `CAP_NET_ADMIN`.

The first delivery pairs exactly two Linux hosts through a small offline
offer/response exchange copied between terminals. It does not contact or
mutate the remote host. At least one host must have a reachable UDP endpoint;
if the responder is behind NAT, it initiates toward that endpoint and uses an
explicit persistent keepalive.

## Scope

- Introduce a durable stack-deployment identity distinct from a stack's local
  display name and YAML path.
- Generate one WireGuard private/public keypair per local pair membership.
- Exchange pair identity, stack identity, public keys, reachable endpoints,
  MTU, and shareable-network manifests through compact, versioned, paste-safe
  offer and response tokens.
- Persist private keys in owner-only state and never emit them in offers,
  responses, logs, diagnostics, or command arguments.
- Create one WireGuard interface in the host namespace and move it into the
  existing shared `vm` network namespace.
- When no VM is running, create a user-owned namespace holder for the pair,
  persist it as runtime state, and make later VM startup reuse that namespace.
- Configure exact peer AllowedIPs, optional endpoint, fixed advertised listen
  ports, automatic non-advertising responder ports, and persistent keepalive.
- Observe handshake age, transfer counters, endpoint, interface identity,
  namespace placement, address, route, and MTU.
- Support explicit reconcile and remove operations after reboot or partial
  failure.
- Preserve invoking-user ownership of the selected state directory during
  privileged operations.
- Make the pair available as an underlay to later features without exposing
  arbitrary host routes to guests.

## Non-goals for the first implementation

- More than two hosts in one pair or a general mesh membership protocol.
- NetBird, OpenVPN, IPsec, or a generic VPN-provider API.
- STUN, TURN, UDP hole punching, relays, endpoint discovery, or guaranteed
  traversal when neither host has a reachable UDP endpoint.
- Installing a daemon, helper executable, setuid binary, or hosted control
  plane.
- SSHing to the peer or running remote `vm` commands automatically.
- Importing, modifying, or sharing an operator's existing WireGuard interface.
- Advertising host or guest subnets through WireGuard.
- Treating an exchanged token as proof of a human or organization identity.
- Treating base64 encoding as encryption, authentication, or secret handling.
- Rotating keys without an explicit re-pair operation in the first delivery.

## Proposed CLI

Pairing is a three-step offline exchange. Each step prints one URL-safe token
that can be selected and pasted directly into the next terminal. No temporary
file is required.

### 1. Create an offer on the reachable host

```sh
vm network pair offer \
  -f site-a/vm.yaml \
  --listen-port 51820 \
  --advertise 203.0.113.10:51820

vmp1o:PHVucGFkZGVkLWJhc2U2NHVybC1wYXlsb2FkPg
```

`offer` creates or resumes a pending local pair record, generates the local
private key if needed, and prints a versioned token containing only public
material. It does not require privilege or create a kernel interface.
`--listen-port` is the intended local WireGuard port; `--advertise` is the
numeric endpoint the peer will configure.

The command prints a short fingerprint covering the pair UUID, deployment UUID,
WireGuard public key, endpoint, pair MTU, and shareable-network manifest. The
operator compares this fingerprint through the same trusted channel used to
move the token.

The token is always emitted as one final line. With `--quiet`, it is the only
standard-output record so users may copy it directly, capture it in a shell
variable, or pipe it to their platform clipboard tool without `vm` depending
on a particular desktop clipboard implementation. Diagnostics and confirmation
prompts do not contaminate machine-readable stdout.

### 2. Accept on the second host

```sh
vm network pair accept \
  -f site-b/vm.yaml \
  --persistent-keepalive 25s \
  'vmp1o:PHVucGFkZGVkLWJhc2U2NHVybC1wYXlsb2FkPg'

vmp1r:PHVucGFkZGVkLXJlc3BvbnNlPg
```

`accept` decodes and validates the offer against the local stack, shows the
remote fingerprint and common shareable segments, generates the responder's
private key, and prints a response token containing the responder's public
material. It attempts to reconcile the local WireGuard runtime. When the
process lacks host-network privilege or reconciliation otherwise fails, the
identity exchange still succeeds and prints an actionable
`sudo vm network pair reconcile <pair>` warning. If the responder has a
reachable endpoint it may also pass `--advertise`; otherwise it relies on
initiating toward the offerer's endpoint and WireGuard endpoint roaming. A
non-advertising responder leaves its listen port at zero so WireGuard chooses a
free local port when the interface comes up. A responder that explicitly
advertises an endpoint binds that endpoint's port.

The response follows the same one-line and `--quiet` stdout contract.

Non-interactive acceptance requires an explicit fingerprint confirmation flag
or a future signed policy; it must not silently trust an arbitrary token.

### 3. Complete on the first host

```sh
vm network pair complete \
  -f site-a/vm.yaml \
  'vmp1r:PHVucGFkZGVkLXJlc3BvbnNlPg'
```

`complete` verifies that the response binds the original offer, shows the
responder fingerprint, and attempts to create the initiator's local WireGuard
runtime. Like `accept`, it preserves the completed identity and prints the
explicit privileged reconcile command when runtime application cannot finish.
When the responder is behind NAT, its keepalive or first encrypted packet lets
the initiator learn the authenticated current endpoint.

### Decode before trusting

```sh
vm network pair decode 'vmp1o:...'
```

`decode` performs strict prefix, base64, version, size, and schema validation
and prints the expanded human-readable offer or response. `accept` and
`complete` show the same material before confirmation. Base64 makes the value
paste-safe; it does not make public topology metadata secret.

### Select an advertised endpoint

```sh
vm network pair endpoints --port 51820
```

`endpoints` inspects non-loopback host addresses and route metadata and prints
candidate numeric endpoints with interface, address scope, and default-route
status. It does not contact an Internet address, query an external discovery
service, modify NAT, or claim that a candidate is reachable from the peer.

When `offer` runs on an interactive terminal without `--advertise`, it opens a
small endpoint selector. The initial implementation may be a numbered,
line-oriented prompt rather than a full-screen terminal UI, but it must show:

```text
Select the endpoint the other host can reach:

  1. 192.168.1.20:51820   enp4s0   private   default route
  2. [2001:db8::20]:51820 enp4s0   global    default route
  3. 10.20.0.4:51820      wg-work  private
  4. Enter another endpoint
  q. Cancel
```

Private, public, link-local, virtual-interface, and non-default-route candidates
are labelled rather than presented as equally likely. Selecting a private
address shows concise guidance that it must be routed from the peer or backed
by an explicit UDP port forward. Manual entry receives the same strict numeric
IP, port, local-listen, and address-family validation as `--advertise`.

Passing `--advertise <IP>:<port>` skips discovery and prompting entirely. If
stdin or stderr is not a terminal, or if `--quiet` or a machine-readable mode
is selected, `offer` never prompts: it requires `--advertise` and fails with a
candidate list and an example retry command when the flag is absent. This keeps
CI and shell automation deterministic and prevents an invisible prompt from
hanging a pipeline.

Prompts, explanations, and candidate tables use the controlling terminal or
stderr. The final offer token retains its one-line stdout contract, so an
interactive selection can still be piped or copied without contaminating the
token. The selected endpoint and listen port are persisted separately so
inspection distinguishes desired advertisement from the local WireGuard
socket.

For hosts on one routed LAN, the selected private address may be directly
usable. A host advertising through NAT must have an operator-managed UDP port
forward whose external address and port are passed explicitly. If only one
host is reachable, that host creates the offer; the other accepts it, initiates
the tunnel, and normally enables persistent keepalive. If neither host has a
reachable UDP endpoint, v1 cannot establish the direct pair.

The first implementation accepts numeric IPv4 or IPv6 endpoints only. DNS,
dynamic endpoint refresh, STUN, PCP, NAT-PMP, UPnP, and relay services require
separate lifecycle and trust decisions.

### Inspect, repair, and remove

```sh
vm network pair list
vm network pair inspect <pair>
sudo vm network pair reconcile <pair>
sudo vm network pair remove <pair>
```

`inspect` separates durable configuration from observed runtime and includes
the last successful handshake, byte counters, configured and learned endpoint,
namespace placement, and actionable drift. It redacts private keys.

`reconcile` recreates only resources whose persisted ownership can be proven.
`remove` removes the local interface and pair state after dependent cross-node
networks have been detached. It never contacts the peer; both hosts must
remove the pair explicitly.

## Pair token format

Tokens use an unmistakable type/version prefix and unpadded URL-safe base64:

```text
vmp1o:<base64url(canonical compact YAML offer)>
vmp1r:<base64url(canonical compact YAML response)>
```

The decoded YAML uses short keys because it is a versioned machine envelope,
not the primary human interface. `decode`, `accept`, and `complete` expand the
keys into descriptive output. A conceptual decoded offer is:

```yaml
p: m_2p49gYToepXDJWg5ynLA
d: ObZ5D3RLSSi4zpy6YLgaoA
k: <wireguard-public-key>
e: 203.0.113.10:51820
w: 1380
s:
  - [mo9dmH-HSnWfZ9vjET4mhw, 7700, 1300]
```

The prefix carries the token type and schema version, so the payload does not
repeat them. UUIDs are encoded as their raw 16 bytes using unpadded base64url;
`decode` expands them to canonical UUID text. The compact envelope omits the
display-only stack name, default VXLAN port, and pair-private addresses.
Addresses are deterministically allocated from the pair UUID and role,
collision-checked locally, and displayed when decoded.

A conceptual decoded response is:

```yaml
p: m_2p49gYToepXDJWg5ynLA
h: <sha256-of-exact-offer-payload>
d: <compact-responder-deployment-uuid>
k: <responder-wireguard-public-key>
```

The response carries no repeated segment manifest: acceptance is all-or-nothing
for the exact offer hash after validation against the responder's local stack.
An optional responder endpoint is included only when explicitly configured.
Any disagreement fails closed before the response is emitted.

Tokens contain public keys and topology metadata, not private keys. They are
still integrity-sensitive: replacing a public key creates a different peer.
The first implementation relies on out-of-band fingerprint comparison rather
than pretending the token is self-authenticating.

Decoded payloads have a small fixed maximum size, segment count is bounded,
duplicate keys and unknown fields are rejected, YAML aliases are forbidden,
and decompression is deliberately absent in v1. Compression adds complexity
while saving little for the expected one-to-few-segment payload. Encoding and
decoding are canonical so rendering the same pending offer reproduces the same
token and fingerprint.

## Data model

The logical persisted shape is:

```text
stack_deployments
  id                       stable local deployment UUID
  stack_name               local stack ownership name
  source_identity          canonical config identity
  created_at

stack_pairs
  id                       shared pair UUID
  local_deployment_id
  remote_deployment_id
  remote_stack_name
  private_key_path         owner-only state artifact
  public_key
  remote_public_key
  local_inner_address
  remote_inner_address
  listen_port
  configured_endpoint
  persistent_keepalive
  wireguard_mtu
  interface_name           persisted Linux name
  desired_state            pending | paired
  operation_state          ready | applying
  offer_digest
  created_at / updated_at
```

Exact schema and foreign keys follow existing migration conventions. Pair
identity is local durable intent; interfaces, namespaces, handshakes, learned
endpoints, and counters are observed runtime.

The deployment UUID must survive stack stop/down if pairing remains. Copying a
state directory to a second host duplicates identity and private keys, so
pair reconciliation detects likely simultaneous use and fails closed where it
can establish that condition.

## Key and address management

- Private keys are generated with WireGuard-compatible cryptographic tooling,
  written atomically with mode `0600`, and passed to kernel configuration via a
  protected file descriptor or owner-only temporary file, never an argv value.
- Public keys are safe to display and are the primary cryptographic peer
  identity.
- The first version allocates one pair-private IPv6 `/127` deterministically
  from the pair UUID, collision-checks it against local routes and other pairs,
  and persists the selected addresses.
- AllowedIPs contain only the remote pair-private address. Pairing never grants
  a peer a route to host, guest, or management subnets.
- The WireGuard MTU is explicit and equal on both sides. Dependent VXLAN MTUs
  must fit beneath it after encapsulation overhead.
- An optional WireGuard preshared key may be added later, but must not be placed
  in a non-secret offer token.

## Privilege and security boundary

Creating a WireGuard interface in the initial host namespace, binding its UDP
socket, and moving it into the `vm` namespace requires host `CAP_NET_ADMIN`.
`vm` never elevates itself. Privileged commands use the existing explicit
`sudo vm ...` model, revalidate state and ownership after elevation, and restore
all state-file ownership to the invoking user.

The host-born WireGuard socket follows the host routing table. The decrypted
interface lives only in the managed namespace and has only its pair-private
address and exact peer route. Cross-node features attach deliberately; pairing
alone does not bridge guest traffic.

WireGuard authenticates the configured public key, not a person, DNS name, or
stack owner. Fingerprint verification is therefore a real acceptance step.
Firewall policy must allow the selected outer UDP listen port. Persistent
keepalive is opt-in and principally intended for a peer behind NAT.

## Lifecycle and failure behavior

- Pending offers are idempotent and may be re-rendered without generating a
  new key or pair UUID.
- An offer may be cancelled before acceptance, deleting its unused private key.
- Accept and complete journal privileged mutation and roll back newly created
  interfaces on failure while retaining enough pending state to retry safely.
- A successful pair may keep the shared `vm` network namespace alive even when
  no VM is running; the exact ownership relationship with existing namespace
  holders must be settled before implementation.
- Host reboot loses runtime but retains pair intent. Explicit privileged
  reconcile recreates the interface after an attached stack VM has established
  the managed namespace; ordinary stack commands warn and never elevate.
- A successful reconcile starts a pair-labelled namespace anchor. This retains
  the managed namespace when its last VM stops. If a later stack start creates
  a replacement namespace, explicit reconcile removes the owned stale link and
  recreates it in the active namespace.
- Endpoint or MTU changes are explicit pair updates with peer agreement, not
  silent local mutations.
- A stale handshake is diagnostic, not by itself proof the peer is broken;
  WireGuard is intentionally quiet without traffic.
- Foreign interfaces occupying a persisted name are reported and untouched.

## Implementation phases

1. Settle deployment identity, offer/response schema, fingerprint UX, pair
   states, endpoint roles, and inner-address allocation.
2. Add domain records, owner-only key artifacts, migrations, state round trips,
   and strict token parsing.
3. Add WireGuard capability detection and configuration behind a fakeable
   backend, including host-birth/network-namespace movement, a pre-VM
   user-owned namespace holder, later VM reuse, and observation.
4. Implement offer, accept, complete, list, inspect, reconcile, cancel, and
   remove with operation journaling and rollback.
5. Integrate deduplicated stack warnings and dependency checks without making
   ordinary stack lifecycle privileged.
6. Complete two-host WireGuard acceptance, transfer durable contracts to
   `docs/`, update `docs/implementation-status.md`, and remove this TODO.

## Verification strategy

- Parser and canonicalization tests for strict token prefixes, unpadded
  base64url, compact YAML, decoded-size limits, malformed input, replay,
  mismatched digests, fingerprint calculation, stack mismatch, and
  segment-manifest disagreement.
- Endpoint-selection tests for candidate ranking and labels, manual entry,
  IPv4/IPv6 formatting, explicit-flag bypass, cancellation, non-interactive
  refusal, and clean token-only stdout.
- Key-generation and redaction tests proving private material never reaches
  argv, JSON inspection, logs, errors, or public pair tokens.
- Migration and round-trip tests for deployments, pending/paired state,
  operation journals, endpoints, addresses, MTU, and key-artifact cleanup.
- Backend tests for WireGuard creation, host birthplace, namespace movement,
  pre-VM namespace retention and reuse, AllowedIPs, endpoints, keepalive,
  rollback, foreign conflicts, and reboot drift.
- CLI tests for explicit privilege guidance, non-interactive fingerprint
  confirmation, invoking-user state ownership, idempotent retries, and
  dependent-resource refusal during removal.
- Two-host live acceptance proving an authenticated handshake, pair-private IP
  traffic in both directions, NAT-side keepalive when available, state-safe
  reboot/reconcile, and clean bilateral removal.

## Acceptance criteria

- Two independent stack deployments can establish one durable WireGuard pair
  without installing a daemon or mutating the remote host automatically.
- No private key leaves its originating host or appears in observable command
  output.
- The decrypted interface is visible inside the intended `vm` namespace while
  its encrypted UDP socket uses ordinary host routing.
- Pair-private IP traffic succeeds bidirectionally and inspection reports a
  current authenticated handshake.
- Repeated offer/accept/complete/reconcile operations are idempotent and recover
  from interruption without silently changing peer identity.
- Reboot drift is explicit and repairable; ordinary stack commands never gain
  implicit privilege.
- Pairing alone does not expose host or guest subnets to the peer.

## Risks

- Token exchange is vulnerable to key substitution unless users genuinely
  compare fingerprints through a trusted channel.
- Neither side being reachable by UDP is unsolved without a relay or NAT
  traversal control plane.
- Incorrect AllowedIPs or routes can leak traffic or create routing loops.
- Private-key persistence raises backup, copied-state, and deletion concerns.
- Moving a host-born interface across namespaces is Linux-specific and needs
  careful teardown when namespace anchors disappear.
- A pair that anchors the shared namespace changes current assumptions about
  when disposable network runtime may vanish.
- `sudo` operations must not leave user state owned by root.

## Unresolved decisions

- Is the three-step offer/accept/complete exchange the right UX, or should a
  future authenticated remote API collapse it after the paste-token contract
  works?
- Must the offerer always advertise the reachable endpoint, or may either role
  do so?
- Should the first selector remain a dependency-free numbered prompt, or is a
  reusable arrow-key terminal selector worth adding for other interactive CLI
  choices?
- Should a later release add pair-private IPv4 in addition to the v1 IPv6
  `/127`?
- Is out-of-band fingerprint confirmation sufficient, or should v1 support a
  secret preshared pairing code?
- Should a later version support a pair update protocol, or should shareable
  segment manifests remain immutable for the pair lifetime?
- Should the current `wireguard-tools` backend eventually move to direct
  generic netlink?
- Is the v1 explicit 1380 WireGuard MTU default conservative enough across the
  underlays operators actually use?
- How should copied state and simultaneous use of one deployment identity be
  detected reliably without a coordinator?
