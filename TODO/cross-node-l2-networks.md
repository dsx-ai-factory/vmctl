# Cross-node L2 networks over paired stacks

Status: in progress; core two-host DHCP dataplane accepted, with observation,
reboot, failure, MTU, and teardown hardening remaining

## Motivation

A managed `vm` network is currently a flat Ethernet segment local to one host.
Two paired stack deployments need selected networks to behave as one broadcast
domain so DHCP, PXE, ARP, IPv6 neighbor discovery, non-IP protocols, and
guest-operated overlays work across hosts without guest changes.

The first delivery targets exactly two Linux hosts. It uses VXLAN to carry
Ethernet frames over the encrypted point-to-point WireGuard underlay created by
`vm network pair`.

## Recommended architecture

WireGuard and VXLAN have separate jobs:

- `vm network pair` supplies authenticated, encrypted L3 reachability between
  pair-private IP addresses.
- One VXLAN VNI per shared segment carries Ethernet frames between the two
  managed bridges.

WireGuard's UDP socket remains in the initial host namespace while its interface
is moved into the shared `vm` network namespace. VXLAN therefore attaches
directly to the managed bridge inside that namespace:

```text
host A                                                            host B

host route -- WG encrypted UDP ═════════════════════ WG encrypted UDP -- host route
                 |                                                        |
             WG interface                                             WG interface
                 |                                                        |
          pair-private IP                                          pair-private IP
                 |                    VXLAN/UDP                           |
VM TAPs -- managed bridge -- VXLAN ========================== VXLAN -- managed bridge -- VM TAPs
```

No host export veth or extra host bridge is required. The WireGuard interface
is shared by every cross-node segment in the pair; each segment receives a
distinct VNI and VXLAN device.

## Scope

- Join matching managed networks across exactly two paired Linux hosts.
- Add a durable, globally shared segment UUID independent of local network
  names and state databases.
- Declare portable cross-node intent in stack YAML.
- Match common segment manifests exchanged during stack pairing.
- Create one VXLAN device per shared segment inside the managed network
  namespace and attach it directly to the existing Linux bridge.
- Use the pair-private WireGuard addresses as fixed VXLAN endpoints.
- Persist VNI, UDP port, inner Ethernet MTU, interface identity, desired state,
  operation state, and pair association.
- Flood broadcast, unknown-unicast, and multicast traffic only to the one
  paired endpoint, while allowing normal MAC learning for unicast.
- Detect missing, partial, conflicting, mismatched, and stale-pair runtime.
- Reconcile runtime after reboot without changing ordinary local-only network
  behavior.
- Provide a two-host acceptance stack with one DHCP server and guests on both
  hosts.

## Non-goals for the first implementation

- Three or more hosts, static full meshes, dynamic membership, or EVPN.
- Raw unencrypted VXLAN over an ordinary routed network.
- Any VPN transport other than the `vm`-managed WireGuard pair.
- Managing guest IP addresses, routing between distinct subnets, or replacing
  DHCP.
- Automatically contacting or mutating the paired host.
- Spanning tree, redundant cross-node paths, loop recovery, or bonding.
- VXLAN multicast-group discovery or an external control plane.
- Joining networks whose segment UUID, VNI, port, or MTU disagree.
- Silently running privileged repair during ordinary `vm stack up`.

## Proposed stack schema

Each participating stack declares the same segment identity and wire format.
Local display names may differ:

```yaml
# site A
networks:
  provisioning:
    mtu: 1300
    cross_node:
      segment: 9a8f5d98-7f87-4a75-9f67-dbe3113e2687
      vni: 7700
      port: 4789
```

```yaml
# site B
networks:
  remote-provisioning:
    mtu: 1300
    cross_node:
      segment: 9a8f5d98-7f87-4a75-9f67-dbe3113e2687
      vni: 7700
      port: 4789
```

`segment` is the logical Ethernet identity. VNI is explicit in v1 so both
operators can audit the actual dataplane identifier; it must fit VXLAN's
24-bit space and be unique among active local segments. Port defaults to 4789.
The ordinary network `mtu` becomes the shared inner Ethernet MTU.

Stack validation is local and strict. Pair offer/response processing compares
the two manifests and fails closed on any shared-segment disagreement before
privileged topology changes.

## Proposed CLI and lifecycle

Cross-node realization is part of the pair lifecycle rather than an unrelated
endpoint-oriented `network join` command:

```sh
vm network pair inspect <pair>
sudo vm network pair reconcile <pair>
```

Pair acceptance/completion creates the WireGuard underlay and realizes every
common cross-node segment in the exchanged immutable manifest. `reconcile`
repairs both the pair and dependent VXLAN devices after reboot or partial
failure.

`vm stack up` creates local networks and records segment intent, but does not
elevate. If a paired segment is not realized, it emits one warning naming the
pair and the explicit reconcile command. Local VMs still start and retain
local L2 connectivity.

Adding or changing shared segments after pairing requires an explicit pair
update or re-pair in v1; it is never inferred from a later local YAML edit.

Before stack teardown can delete a paired network, the pair must be updated or
removed on that host. An unprivileged `stack down` refuses with an actionable
command rather than stranding privileged topology.

Inspection reports:

- local network and bridge;
- shared segment UUID, VNI, port, and MTU;
- pair identity and local/remote WireGuard addresses;
- VXLAN interface identity and bridge membership;
- forwarding-database state and learned remote MACs;
- effective link MTUs and runtime classification; and
- last pair handshake age inherited from pair diagnostics.

## Data model

Add one local segment row per cross-node network:

```text
network_segments
  network_id             local managed-network foreign key, unique
  segment_id             globally shared UUID
  vni                    24-bit VXLAN identifier
  udp_port               default 4789
  mtu                    inner Ethernet MTU
  pair_id                paired-stack foreign key
  vxlan_interface        persisted Linux interface name
  desired_state          joined | detached
  operation_state        ready | applying
  created_at / updated_at
```

The stack declaration supplies segment UUID, VNI, port, and MTU. Pairing binds
the local segment to one remote deployment only after both manifests match.
The pair supplies fixed local and remote L3 endpoints. Linux links, FDB entries,
bridge membership, learned MACs, and counters remain observed runtime.

Segment identity must participate in stable guest-MAC derivation so two state
databases understand that the networks form one collision domain. Machine UUIDs
remain globally random. Duplicate observed MACs fail diagnostics rather than
being rewritten automatically.

## MTU contract

The network MTU is the inner Ethernet frame size. It must fit below the
WireGuard interface MTU after VXLAN UDP/IP overhead. Both stacks must declare
the same value, and pair processing validates:

```text
network MTU + VXLAN/IP overhead <= WireGuard MTU
```

The exact overhead depends on whether pair-private endpoints use IPv4 or IPv6.
The implementation must calculate it rather than embed one unexplained default.
Acceptance includes full-size frames and negative tests where small pings work
but larger traffic would exceed the configured path.

Outer physical path MTU remains a WireGuard-pair concern. Cross-node inspection
shows both the WireGuard and inner Ethernet MTUs so layered failures are
diagnosable.

## Security and privilege boundary

VXLAN traffic is sent only through pair-private WireGuard addresses and exact
AllowedIPs. It is therefore encrypted and authenticated by the paired public
keys before entering the host underlay. V1 does not expose a raw-VXLAN mode.

Encryption does not make the shared Ethernet segment a security boundary. The
paired host and its guests may observe or spoof Ethernet, ARP, DHCP, IPv6 router
advertisements, DNS, PXE, and other L2 traffic. Pair fingerprints identify the
WireGuard keys being trusted; segment sharing deliberately grants broad L2
access to that peer.

VXLAN creation inside the already-owned user/network namespace may be
unprivileged once the WireGuard interface exists there. Pair creation,
namespace movement, and host UDP setup remain explicit privileged operations.
The implementation must document which reconcile steps require host
`CAP_NET_ADMIN` and never elevate automatically.

## Lifecycle and failure behavior

- Local traffic continues when the pair or VXLAN endpoint is absent.
- Pair loss does not destroy or restart local VMs.
- Reboot removes runtime links but retains desired pair and segment state;
  explicit pair reconcile recreates WireGuard first and VXLAN second.
- VXLAN creation journals intent and rolls back only newly created owned links
  on failure.
- A foreign link occupying the persisted interface name is reported and left
  untouched.
- Segment UUID, VNI, port, and MTU are immutable for one pair manifest and
  require explicit pair update or re-pair.
- Pair removal refuses while cross-node segments depend on it unless the
  operation explicitly detaches those segments in a defined order.
- Because v1 has exactly one remote endpoint, it cannot create an accidental
  VXLAN full-mesh loop. Local bridge loops remain outside `vm` ownership.

## Implementation phases

1. Complete and accept `TODO/stack-pairing.md` with two-host WireGuard L3
   connectivity and namespace placement.
2. Settle stack schema, shared-segment identity, immutable manifest exchange,
   pair-update behavior, and exact MTU calculation.
3. Add segment records, migrations, stable VXLAN interface identity, and state
   round-trip tests.
4. Implement VXLAN creation, bridge attachment, FDB behavior, observation,
   rollback, and conflict detection inside the managed namespace.
5. Integrate pair acceptance/completion/reconcile ordering and deduplicated
   stack warnings without implicit privilege.
6. Add teardown dependency checks, explicit detach/update behavior, and
   pair/segment diagnostics.
7. Complete two-host encrypted L2 acceptance, transfer durable contracts to
   `docs/`, update `docs/implementation-status.md`, and remove this TODO.

## Verification strategy

- Strict YAML tests for UUID, VNI range and collision, UDP port, MTU, unknown
  fields, local duplicate segments, and immutable drift.
- Pair-manifest tests for different local names, exact matches, missing remote
  segments, mismatched VNI/port/MTU, stale responses, and explicit updates.
- Migration and round-trip tests for pair binding, operation journal, stable
  interface name, deletion constraints, and rollback.
- Backend tests for VXLAN creation over the WireGuard interface, bridge
  attachment, exact endpoint selection, FDB behavior, MTU, namespace placement,
  foreign conflicts, partial state, and reboot loss.
- CLI tests for pair reconcile ordering, unprivileged warnings, idempotency,
  stack teardown refusal, pair removal dependencies, and redacted inspection.
- Ship one small acceptance image whose boot logic is configured entirely by
  stack environment variables. On host A it runs dnsmasq with a static address
  and a bounded DHCP pool; on host B the same image runs only a DHCP client.
  The image is built or transferred through `vm`, never through a lower-level
  image or hypervisor command.
- Exactly two physical-host acceptance nodes proving:
  - an authenticated WireGuard handshake;
  - VXLAN packets use only pair-private addresses;
  - one VM on host A is the only DHCP server and leases an address to one VM on
    host B;
  - the host-B VM can reach the host-A VM at the leased subnet address;
  - ARP or IPv6 neighbor discovery crosses the tunnel;
  - broadcast and unicast work bidirectionally;
  - full-size frames obey the declared MTU;
  - neither stack creates a host network export, VLAN interface, guest-subnet
    route, or host-side bridge outside the retained `vm` namespace;
  - peer loss leaves local L2 functional; and
  - reboot/reconcile and bilateral cleanup are deterministic.

The canonical live topology is deliberately only two VMs:

```text
host A vm namespace                              host B vm namespace

DHCP-server VM -- bridge -- VXLAN == WG == VXLAN -- bridge -- DHCP-client VM
```

The server receives its address, pool, and role through stack `env`; the client
starts with no configured IPv4 address. Acceptance uses `vm shell --` to prove
the client acquired a lease from the remote VM and can exchange traffic with
it. Host-side proof comes from `vm network pair inspect` and `vm network
inspect`, not ad hoc `ip`, `bridge`, `wg`, QEMU, or namespace commands.

## Acceptance criteria

- Two independently managed stacks attach VMs to one explicitly shared,
  encrypted Ethernet segment without guest changes.
- The only cross-host L2 path is VXLAN over the `vm`-managed WireGuard pair.
- DHCP, neighbor discovery, broadcast, and unicast cross in both directions.
- A two-VM test proves that the only DHCP server is a guest on the opposite
  host and that the client requires no preconfigured address.
- The shared segment requires no host VLAN, guest-subnet route, exported veth,
  or separately configured host bridge; all L2 realization is owned by `vm`
  inside its retained namespace.
- Segment identity, VNI, port, and MTU disagreement fails before incompatible
  bridges are joined.
- Local-only networks and local traffic are unaffected by pair failure.
- Ordinary VM lifecycle stays daemonless and rootless; privileged pair repair
  is explicit.
- Reboot, interruption, peer loss, repeated reconcile, foreign conflicts, and
  teardown have deterministic recovery behavior.
- No external VPN service, raw VXLAN mode, second executable, or remote
  mutation is required.

## Risks

- Pairing deliberately extends DHCP, ARP, IPv6 RA, broadcast, and spoofing
  failure domains across hosts.
- Layered WireGuard and VXLAN MTUs can produce subtle failures visible only to
  larger packets.
- An accepted but malicious peer has full L2 access despite transport
  encryption.
- Namespace-anchor loss can remove both pair and VXLAN runtime simultaneously.
- A copied state directory can duplicate pair keys, segment identity, machine
  identity, or interface ownership.
- Pair manifests can become stale as stack YAML evolves without a deliberate
  update protocol.
- Host firewall and NAT policy may permit a handshake intermittently while
  causing unstable overlay behavior.

## Alternatives considered

### WireGuard without VXLAN

WireGuard transports IP and cannot preserve DHCP broadcast or arbitrary
Ethernet semantics by itself. It is the encrypted underlay, not the L2
mechanism.

### Raw VXLAN

Raw VXLAN would reduce setup but provides no confidentiality or peer
authentication. V1 intentionally requires the managed WireGuard pair so its
acceptance contract is secure by default.

### GRETAP over WireGuard

GRETAP can carry Ethernet between two endpoints, but VXLAN provides an explicit
24-bit segment identifier and a clearer path to multiple independent L2
segments over one pair.

## Unresolved decisions

- Should `cross_node` remain in stack YAML as proposed, or should pairing
  consume an external network declaration?
- Are shared segments fixed for the pair lifetime, or may a signed/versioned
  pair update add and remove them without rotating WireGuard identity?
- Should VNI be mandatory or deterministically derived from segment UUID with
  collision checks?
- Does pair completion realize every common segment automatically, or only
  WireGuard until explicit `pair reconcile`?
- Should a pair keep the shared network namespace alive when all VMs stop?
- What exact WireGuard and Ethernet MTU defaults should be recommended?
- Should pair-private endpoints use IPv4 or IPv6 for VXLAN?
- How should stack down behave when local VMs are stopped but paired segment
  intent remains?
- Is bridge STP explicitly disabled for the two-node topology, or left at the
  Linux default with loop prevention enforced structurally?
