# Publish network services to host ports

Status: planned

## Motivation

Managed networks are isolated flat-L2 segments. `vm network export` can attach
one of those segments to the initial host network namespace, but the exported
veth is intentionally unnumbered and grants no TCP or UDP access by itself.
Users need a narrower way to reach selected machine endpoints such as a
Kubernetes NodePort, a temporary `kubectl port-forward` listener, or a BMC API
without manually maintaining host addresses and nftables rules.

The intended user model is:

```sh
vm network publish site-controller 8443:site-controller-1:30443
```

This publishes a loopback-only host port through the exported
`site-controller` network to port 30443 on `site-controller-1`. Kubernetes must
first make a service reachable on that instance through NodePort or an
explicitly bound `kubectl port-forward`. ClusterIP, MetalLB, ingress, and
service selection remain Kubernetes concerns; `vm` only owns the
host-to-machine publication.

## Scope

- Add a durable host IPv4 address property to a managed network.
- Publish selected host TCP ports only to a machine attached to that network.
- Resolve a machine target through its attachment to the named network, not
  through its first NIC or a host-global name lookup.
- Require the selected attachment to declare a static IPv4 address in
  `MachineNIC.IP` and verify its live ownership by the attachment's stable MAC.
- Use the existing stable network export as the L2 path into the managed
  network.
- Publish only on host loopback in the first version. Physical-LAN ingress has
  distinct forwarding and firewall semantics and is deferred.
- Persist publication intent and distinguish it from disposable veth,
  address, route, conntrack, and nftables runtime state.
- Add inspect, list, unpublish, and explicit reconciliation behavior.
- Make normal machine and network destruction refuse to leave dangling
  publications.
- Make forced destruction withdraw affected publications before continuing.
- Define how a future VM-owned DHCP/IPAM service could provide authoritative
  target addresses without making it a prerequisite for the first version.

## Non-goals for the first implementation

- Discovering an IPv4 address by asking a MAC address for it. ARP resolves a
  known IPv4 address to a link-layer address; it provides no standard reverse
  MAC-to-IP query.
- Treating a passive ARP/neighbour-table observation as durable identity.
- Sweeping a subnet to guess which address currently uses a recorded MAC.
- Automatically choosing an address from a DHCP pool that `vm` does not own.
- Publishing directly to an arbitrary IP address, Kubernetes ClusterIP,
  MetalLB VIP, DNS name, or other non-machine endpoint on the segment.
- Shipping a DHCP server, DNS server, Kubernetes controller, ingress
  controller, or service load balancer as part of port publication.
- Making guest IP metadata configure an arbitrary guest.
- Publishing a machine attachment whose `MachineNIC.IP` is unset or whose
  declared address cannot be verified as live on the recorded MAC.
- Publishing SCTP, ICMP, raw Ethernet, multicast, or broadcast traffic.
- Transparent interception of arbitrary host traffic.
- Making a default publication reachable from the physical LAN.
- Replacing full L2 network export for DHCP, PXE, LLDP, packet capture, or
  other protocols that cannot be represented by a TCP or UDP mapping.

## Addressing constraints and decisions

An exported veth has Ethernet connectivity but no usable L3 identity. A
host-originated connection needs a source address that the target regards as
on-link, or a separately configured route in every guest. Port publication
therefore requires one host address in the managed network's prefix and uses
that address for return-path-safe source NAT.

There is no collision-safe automatically chosen IPv4 address on a network
whose addressing and DHCP server belong to the user. `10.0.0.0` is especially
unsuitable as a universal default: it is commonly a network address when used
with a `/24`, has no prefix information by itself, and may overlap the host,
VPN, guest, or client DHCP configuration.

The first implementation should consequently use these rules:

- `host_ip` is a property of the network and includes its prefix length, for
  example `10.120.0.254/24`.
- All publications on a network use that network's one `host_ip`; a
  per-publication source address is not supported.
- `vm network publish --host-ip <CIDR>` may establish the network property when
  it is currently unset. It is not a temporary override. Supplying a different
  value later fails and directs the user to the eventual explicit network
  configuration command.
- Stack-managed networks declare `host_ip` in YAML. An external network may
  reference an already persisted host address but cannot silently change it.
- Until `vm` owns a subnet allocation policy, omission means "unset," not a
  fabricated address. Publication fails with an actionable request for
  `--host-ip` or stack `host_ip`.
- If VM-owned IPAM is implemented later, a network with an explicit managed
  subnet may default `host_ip` from a reserved, excluded host-address slot.
  That default must never be selected from a client-owned DHCP pool.

This deliberately distinguishes "the default host IP used by publications on
this network" from "an address that `vm` can safely invent by default." The
former belongs in the network model now. The first version deliberately has no
automatic host-IP value; automatic allocation requires owned IPAM.

## Proposed CLI

### Publish a machine port

The compact form is optimized for the common case:

```sh
sudo vm --state-dir .state network publish \
  --host-ip 10.120.0.254/24 \
  site-controller 8443:site-controller-1:30443
```

The mapping grammar is:

```text
<host-port>:<machine>:<target-port>[/tcp]
```

TCP is the first-version default and only initially supported protocol. The
command resolves `site-controller-1`, verifies that it has exactly one
attachment to `site-controller`, and requires that attachment to have a
declared static IPv4 address in `MachineNIC.IP`. The stable machine and network
UUIDs plus the attachment's stable MAC, rather than its current display name,
are retained as target identity.

The canonical long form avoids overloading colon-separated syntax:

```sh
sudo vm --state-dir .state network publish site-controller \
  --listen 127.0.0.1:8443 \
  --machine site-controller-1 \
  --target-port 30443 \
  --protocol tcp
```

The target machine name is input convenience only. Durable state retains its
UUID and network attachment. Each apply reads the declared address from that
attachment and verifies its live MAC ownership; the compact publication syntax
does not accept a separate target address.

Publishing is idempotent for an identical network, listener, protocol, and
target. A conflicting mapping fails without replacing either publication.
Host bind conflicts are checked against both persisted state and live kernel
state; live state remains authoritative because another process or `vm` state
directory may already use the port.

Publication may ensure or repair the existing network export as part of the
same explicit privileged operation. Failure must preserve the prior desired
state and clean up only links, addresses, and rules proven to belong to the
attempt.

When stack YAML has already declared publications, omitting a mapping applies
or repairs all desired publications for the network:

```sh
sudo vm --state-dir .state network publish site-controller
```

This form does not invent publications and fails if the network has no
persisted desired mappings.

### Unpublish and inspect

```sh
sudo vm --state-dir .state network unpublish site-controller 8443/tcp
vm --state-dir .state network inspect site-controller
vm --state-dir .state network list
vm --state-dir .state network reconcile
```

`unpublish` removes the owned runtime rule and durable publication. If stable
publication names prove necessary before implementation, add an explicit
`--name` rather than making target text the identity. Network inspection shows
the host IP, desired mappings, resolved target, and observed runtime state.

### Destruction

Normal destruction fails closed:

```text
network "site-controller" has published ports; run `vm network unpublish ...`
or retry with `vm network destroy -f site-controller`
```

`vm network destroy -f <network>` performs the following ordered operation:

1. resolve the exact network and snapshot its publications;
2. withdraw every owned forwarding/NAT rule for that network;
3. remove their durable publication rows;
4. hide the owned network export when it is present;
5. continue ordinary network destruction.

Force does not destroy attached machines and does not remove foreign rules or
interfaces merely because they resemble a publication. If machines still use
the network, destruction fails after publication withdrawal with the existing
machine-reference error. Retry remains safe.

The existing `vm destroy -f <machine>` already means "terminate if necessary
and destroy." When a machine is the target of a publication, non-forced
machine destruction must fail with the referencing mappings. Forced machine
destruction should first unpublish mappings targeting that machine, then apply
its existing forced lifecycle behavior.

## YAML representation

Network properties and publications remain network-scoped because the named
network selects the target machine attachment and owns the host ingress path:

```yaml
networks:
  site-controller:
    mtu: 1500
    host_ip: 10.120.0.254/24
    publish:
      - name: node-api
        listen: 127.0.0.1:9443
        target:
          machine: site-controller-1
          port: 30443
        protocol: tcp
```

Strict validation rejects unknown machines, machines not attached to the
containing network, duplicate names, duplicate host listeners, unsupported
protocols, invalid listener addresses, or ports outside 1 through 65535.
`stack config` emits the structured canonical form rather than compact
strings.

Stack `up` validates and persists publication intent after creating the target
machines, but it does not require privilege, invoke `sudo`, or mutate the
initial host network namespace. It reports each publication as pending or
drifted and prints the exact `sudo vm network publish <network>` command needed
to apply it. A later unprivileged `stack up` continues to inspect and report
runtime state without silently repairing it.

Stack `down` refuses while a stack-owned publication remains applied and
prints the exact privileged unpublish command. The user or example workflow
withdraws those mappings before retrying ordinary unprivileged teardown. An
external network publication needs an explicit ownership rule: the preferred
initial behavior is to allow a stack-owned publication on an external network
while never granting the stack ownership of the network or pre-existing
export.

## Minimal acceptance example

Add `examples/network-publish/` with one amd64 Ubuntu VM and no Kubernetes
dependency:

```text
examples/network-publish/
  README.md
  run.sh
  verify.sh
  vm.yaml
  web/Image.pkr.hcl
```

The image installs nginx, writes a fixed response such as
`vm network publish works`, and configures its one runtime NIC with the exact
static address declared in the stack. The stack is intentionally small:

```yaml
name: network-publish

builds:
  web:
    directory: web
    tag: network-publish/web

networks:
  web:
    host_ip: 10.140.0.254/24
    publish:
      - name: http
        listen: 127.0.0.1:18080
        target:
          machine: web
          port: 80
        protocol: tcp

vms:
  web:
    build: web
    nics:
      - network: web
        ip: 10.140.0.10/24
        mac: 52:54:00:14:00:10
    wait_ready: true
```

The runnable workflow is:

```sh
just build
build/bin/vm --state-dir .state stack up \
  -f examples/network-publish/vm.yaml
sudo build/bin/vm --state-dir .state network publish web
curl -fsS http://127.0.0.1:18080/
sudo build/bin/vm --state-dir .state network unpublish --all web
build/bin/vm --state-dir .state stack down -f \
  examples/network-publish/vm.yaml
```

`verify.sh` performs the curl and compares the complete response body to the
checked-in expected value. It also verifies that an adjacent unpublished
loopback port fails and that no whole-prefix route for `10.140.0.0/24` was
installed. `run.sh` performs unprivileged build/start, prints the explicit
privileged publication step, invokes verification after publication, and
provides actionable cleanup guidance without attempting to acquire privilege
itself.

## Target address resolution

Machine publication uses all three identity fields on the selected attachment:
immutable network UUID, stable MAC, and explicitly declared static IP. The
first-version resolution sequence is:

1. Require the target machine to be running.
2. Resolve exactly one attachment whose immutable network UUID matches the
   named network.
3. Require `MachineNIC.IP` to contain one normalized IPv4 address and prefix.
4. Require that address and the network's `host_ip` to be distinct usable
   addresses in the same prefix.
5. Send an ARP query for the declared target address over the exported network.
6. Require a reply from exactly the attachment's recorded MAC. No reply,
   multiple responding MACs, or a different responding MAC is a conflict.
7. Only then install or repair the forwarding rules.

ARP is validation here, not discovery. `vm` starts with the explicitly
declared static address and asks whether that address is currently owned by the
expected NIC. It never sweeps the subnet or asks a MAC to reveal an address.
Reverse ARP is obsolete and not generally served by contemporary guests.

The existing design contract says IP intent does not itself configure an
arbitrary guest. Publication must retain that distinction: `MachineNIC.IP`
declares the address the user promises to configure statically, while the live
ARP/MAC check proves the running guest currently claims it. An address that is
merely written to SQLite but absent from the guest cannot be published.

Start and explicit reconciliation repeat the ARP/MAC validation before
installing or repairing rules. Stopping a target machine withdraws the runtime
publication while retaining desired state; a later start revalidates and
restores it. Unexpected guest or QEMU death may leave stale kernel rules until
the next lifecycle command or explicit reconciliation, which must fail closed
when target identity cannot be revalidated.

DHCP can be authoritative only when its server or lease database is owned by
or explicitly integrated with `vm`. DHCP lease query is optional and cannot be
assumed for an arbitrary client-owned server. Passive DHCP/ARP observation also
misses static addresses, traffic that occurred before observation, and leases
created while `vm` was not running.

## Relationship to first-class DHCP and IPAM

Docker-style reliable name-to-address resolution works because the runtime
owns the subnet, address pools, endpoint allocation, and lease lifecycle. A
future first-class `vm` network service could similarly declare:

```yaml
networks:
  managed:
    subnet: 10.130.0.0/24
    host_ip: auto
    dhcp:
      pool: 10.130.0.100-10.130.0.199
      reservations:
        node-1: 10.130.0.11
```

Such a feature would reserve the host address outside every dynamic pool,
persist leases keyed by stable network and machine/MAC identities, and expose
an authoritative address provider to publication. It is independently
deliverable and must receive its own TODO before implementation; this plan
does not quietly embed a DHCP server into `network publish`.

Port publication on an externally administered network requires an explicit
`host_ip`, a declared static target address, and successful live ARP/MAC
validation even if managed DHCP/IPAM is added for VM-owned networks later.

## Proposed data model

Extend durable network state with an optional normalized prefix:

```go
type Network struct {
    // existing fields
    HostIP string `json:"host_ip,omitempty"` // canonical address/prefix
}
```

Add one durable row per publication:

```go
type PortPublication struct {
    ID              string
    NetworkID       string
    Name            string
    ListenAddress   string
    HostPort        uint16
    Protocol        string
    TargetMachineID string
    TargetPort      uint16
    DesiredState    string
    OperationState  string
    CreatedAt       time.Time
    UpdatedAt       time.Time
}
```

The database enforces uniqueness of publication name and
listener-address/protocol/host-port within one state database. The target
machine uses a foreign key that blocks ordinary deletion. The publication does
not duplicate its IP: each application resolves the target machine attachment
and uses its current declared `MachineNIC.IP`, guarded by live MAC validation.

Observed state records or computes the current host address, exact owned
nftables objects, target resolution, export runtime, and any conflict. Kernel
handles and process IDs are not durable identity. nftables tables, chains,
sets, maps, and comments must carry a stable ownership marker derived from the
publication UUID so reconciliation never deletes a foreign rule.

## Runtime and security model

The initial backend uses host-side nftables DNAT plus source NAT over the
exported veth. For this example:

```text
network host_ip:                 10.120.0.254/24
target MachineNIC.IP:            10.120.0.11/24
publication:                     127.0.0.1:8443 -> target:30443
exported host veth:              vmx...
```

the packet path is:

```text
host client
127.0.0.1:ephemeral -> 127.0.0.1:8443
        |
        | nft output DNAT
        v
127.0.0.1:ephemeral -> 10.120.0.11:30443
        |
        | route through vmx...; nft postrouting SNAT
        v
10.120.0.254:translated -> 10.120.0.11:30443
        |
        | exported veth -> managed bridge -> target NIC
        v
target reply -> conntrack reverse SNAT/DNAT -> host client
```

The host address should be installed on the exported veth as a `/32` with no
automatic prefix route, while its persisted `/24` remains the addressing and
validation prefix. Each distinct active target receives an owned host `/32`
route through the exported veth with `src 10.120.0.254`. This supplies ARP and
return-path connectivity without installing a connected route that makes the
entire managed `/24` directly reachable from the host. Routes are reference
counted across publications and removed after the last publication using that
target is withdrawn.

An owned nftables output rule matches the exact loopback address, protocol,
and host port and DNATs only that flow to the verified static target address
and port. An owned postrouting rule matches the translated flow and exported
interface and SNATs it to the network `host_ip`. Conntrack performs the reverse
translations for replies, so the host application continues to see
`127.0.0.1:8443` as its peer.

This first path handles host-originated loopback connections and does not
enable system-wide IPv4 forwarding. Accepting traffic arriving on a physical
host interface would additionally require prerouting DNAT, forward-chain
policy, `net.ipv4.ip_forward`, and an explicit exposure/security contract; it
is deferred rather than hidden behind a non-loopback `--listen` value.

The backend prototype must prove local-loopback traffic, `/32` routing, ARP,
return traffic, conntrack, multiple mappings, route reference counting, and
teardown semantics on supported Linux hosts before this mechanism becomes
contractual. `vm` must not append opaque shell fragments or flush shared host
tables.

Publishing, unpublishing, assigning the host veth address, and changing host
nftables require explicit privilege in the initial host network namespace.
The CLI follows the existing network-export rule: attempt as invoked, never
run `sudo`, and print the exact retry command when capability checks fail.

Security defaults are:

- require `127.0.0.1` in the first version and reject wildcard, physical-host,
  or other non-loopback listeners;
- never infer a target from DNS search paths or neighbour caches;
- validate that the target machine belongs to the named network;
- preserve user ownership of the repository-local state database across sudo;
  and
- remove only rules and addresses whose stable ownership can be proven.

UDP requires separate design for idle timeouts, conntrack cleanup, fragments,
and failure reporting. It should be added only after TCP behavior is accepted.

## Implementation phases

1. Prototype host-veth `/32` addressing, per-target `/32` routes, and loopback
   TCP DNAT/SNAT against a live exported network; prove that no whole-prefix
   route or global IP-forwarding sysctl is required.
2. Implement static attachment resolution and live ARP/MAC ownership
   validation in the rootless managed network namespace.
3. Add the network `host_ip` migration, validation, storage, inspection, and
   strict stack normalization without yet enabling publication.
4. Add publication domain state, migration, target resolution, uniqueness,
   ownership markers, and ordinary/forced reference-integrity behavior.
5. Implement privileged publish, unpublish, observe, rollback, and explicit
   reconciliation for TCP.
6. Add `network destroy -f` and extend machine `destroy -f` with ordered,
   idempotent unpublication.
7. Integrate stack publication ordering, ownership, drift warnings, and
   teardown.
8. Add and live-accept `examples/network-publish/`, then use the same
   machine-targeted contract for a NICo API endpoint made reachable on one
   site-controller instance and transfer accepted contracts to `docs/`.
9. Decide from live evidence whether UDP belongs in this feature's next phase
   and whether first-class DHCP/IPAM should be planned separately.

## Verification strategy

- Migration tests from every supported schema revision with unset `host_ip`
  and no publications.
- Address tests rejecting unspecified, multicast, network, broadcast,
  loopback-as-network-source, out-of-prefix, and malformed host addresses.
- CLI parser tests for compact and long forms, IPv4 literals, protocol and port
  bounds, UUID-prefix resolution, and actionable ambiguity errors.
- Target-resolution tests for multi-NIC machines, absent static IP declarations,
  wrong prefixes, exact MAC matches, missing ARP replies, duplicate IP owners,
  wrong network attachments, changed display names, and deleted references.
- Tests that populate `MachineNIC.IP` without configuring that address in the
  guest and prove publication fails live validation.
- State tests for publication/listener uniqueness, stable UUIDs, ownership,
  interrupted operations, and foreign-key behavior.
- nftables runner tests asserting exact owned tables/rules and refusing
  identity conflicts without flushing unrelated host policy.
- Live rootless-VM plus privileged-host tests proving a loopback TCP listener
  reaches only the intended guest port and preserves return traffic.
- Live tests for a NodePort and a
  `kubectl port-forward --address 0.0.0.0` listener on a target machine.
- Acceptance tests for the single-VM nginx example, its fixed response body,
  explicit privileged apply/withdraw steps, and clean stack teardown.
- Negative tests proving the default listener is not reachable through a
  physical host interface.
- Route tests proving publication adds only the host address and target `/32`
  routes, never a connected route for the whole managed prefix.
- Port-conflict tests against another process, another publication, and a
  separate `vm` state directory.
- Reboot/drift tests proving durable intent survives while absent runtime is
  reported and explicit reconciliation restores exact identity.
- Failure-injection tests after export, address assignment, DNAT, SNAT, state
  commit, and partial unpublication.
- `network destroy -f` and machine `destroy -f` tests proving publications are
  withdrawn first, foreign rules survive, attached-machine protections remain,
  and retry after interruption is safe.
- Stack validation, up/down ownership, race tests, vet, and whitespace checks.

## Acceptance criteria

- A user can publish `127.0.0.1:<port>` to a known machine port on a named
  managed network without manually running `ip` or `nft` commands.
- The minimal Ubuntu/nginx example starts one VM, applies the YAML-declared
  publication explicitly, returns its exact expected body to a host `curl`,
  and tears down without residual routes, nftables rules, or veths.
- Arbitrary in-network IPs, Kubernetes service addresses, and MetalLB VIPs are
  rejected as publication targets.
- The network's explicit `host_ip` supplies a working return path and is never
  selected from an externally owned DHCP pool by guesswork.
- Publication requires a declared static `MachineNIC.IP`; DHCP-only or
  address-unknown machine attachments are rejected in the first version.
- The declared address is used only after a live ARP response matches the
  attachment's stable recorded MAC; unavailable or ambiguous observations fail
  closed.
- No ARP sweep or reverse-MAC guess becomes desired configuration.
- Identical publication is idempotent, conflicting publication fails closed,
  and all runtime objects have stable provable ownership.
- Publications are loopback-only in the first version.
- The first implementation rejects non-loopback listeners and does not enable
  global host IPv4 forwarding.
- Normal machine/network destruction reports blocking publications.
- `vm network destroy -f` unpublishes and hides owned network state before
  destruction while retaining the existing refusal to destroy a network used
  by machines.
- `vm destroy -f` withdraws publications targeting that machine before its
  existing stop/kill and deletion behavior.
- Stack teardown removes only stack-owned publications and never deletes an
  external network or foreign host firewall policy.
- Missing veth, address, or nftables runtime is observable as drift and can be
  repaired without changing durable publication identity.
- The documentation states that DHCP/IPAM ownership, not ARP, is the path to
  reliable automatic address selection and machine address discovery.

## Known consumers

- `examples/nico-e2e/` may expose a NICo API NodePort or a temporary
  port-forward listener on a site-controller instance while retaining its
  isolated site-controller and OOB networks. Publication does not understand
  or directly target the MetalLB VIP.
- `examples/network-publish/` is the minimal first acceptance consumer and
  keeps nginx, one static NIC, and one loopback TCP mapping independent from
  Kubernetes.
- BMC and PXE examples may publish HTTP/Redfish control endpoints, while their
  DHCP/PXE broadcast traffic continues to require ordinary L2 networking.

## Risks

- A wrong `host_ip` can collide with a static guest, DHCP lease, router,
  service VIP, VPN route, or another host using an exported network.
- nftables output and prerouting behavior differs for loopback, wildcard, and
  specific-address listeners; an attractive CLI must not precede a working
  packet-path prototype.
- Host firewall managers may reorder, replace, or reject independently owned
  nftables objects.
- Incorrect address flags or routes could accidentally make the full managed
  prefix reachable from host processes; the implementation must use a `/32`,
  suppress the automatic prefix route, and test the resulting route table.
- Kernel state disappears on reboot while SQLite intent remains.
- Target IP metadata can be stale because `vm` does not currently configure
  guest addresses; live MAC validation is required but cannot prove the guest
  will continue holding that address after validation.
- A guest reconfiguration or duplicate-address event can invalidate a mapping
  between daemonless reconciliation runs.
- Force cleanup spanning rules, export state, and database rows cannot be one
  kernel/database transaction and must be journaled for safe retry.
- Supporting arbitrary DNS targets or UDP too early would obscure ownership,
  freshness, and teardown semantics.
- First-class DHCP would add a long-lived network service and substantially
  expand the current daemonless flat-L2 product contract.

## Unresolved decisions

- Whether a network should also gain an explicit `subnet` property immediately
  instead of temporarily deriving the target prefix from `host_ip`.
- Whether `publish --host-ip` may initialize only an unset property or whether
  a separate `vm network configure` command is required from the start.
- Whether a later QGA address provider may support dynamically configured
  machines without weakening the static-address first-version contract.
- Whether a bounded IPv4 ARP sweep is ever accepted; the proposed first
  version explicitly rejects it.
- Whether `publish` automatically creates/repairs the L2 export or requires a
  preceding `vm network export` command.
- Whether publication identity is a required name, a generated UUID selected
  by host port, or both.
- Whether `network unpublish` retains hidden desired identity like
  `network hide`, or deletes publication state entirely.
- Whether stack-owned publications are permitted on external networks in the
  first version.
- Whether a later release supports physical-interface listeners with explicit
  host forwarding and firewall policy; they are rejected in the first version.
- Whether nftables is the only supported backend or a userspace TCP relay is
  needed where host firewall mutation is unavailable.
- Whether TCP-only is sufficient for initial NICo and Kubernetes consumers.
- When demand justifies a separate first-class DHCP/IPAM TODO and what process
  owns its daemonless-or-helper lifecycle.
