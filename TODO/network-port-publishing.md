# Publish machine ports through QEMU egress

Status: planned

## Motivation

Users need to reach selected services in running VMs from host processes. A
typical development workflow starts a Docker-published nginx service inside an
Ubuntu VM and then wants a stable host endpoint:

```sh
vm shell web docker run -d --name nginx -p 80:80 nginx
vm publish 8888:web:80
curl http://127.0.0.1:8888/
```

Managed `vm` networks are intentionally flat L2 segments rather than managed
subnets. Port publication must not infer a subnet from `MachineNIC.IP`, assign
an address to a network export, discover guest addresses with ARP, or turn
network publication into implicit IPAM.

Machines with `allow_egress` already have a QEMU userspace network backend.
QEMU can add and remove host-forwarding rules on that backend while the VM is
running. Reusing it provides dynamic, rootless TCP publication without adding
a NIC, changing guest routes, or involving a managed L2 network.

## Scope

- Add machine-owned TCP port publications.
- Require the target machine to be running with `AllowEgress` enabled.
- Bind every first-version host listener to `127.0.0.1`.
- Require the user to select a host port and guest port.
- Add and remove QEMU `hostfwd` rules dynamically through the machine's private
  QMP monitor.
- Persist desired publications in SQLite and reapply them when a machine
  restarts.
- Expose publication state through list, machine inspection, JSON output, and
  shell completion.
- Support the same publication intent in strict stack YAML.
- Make ordinary machine destruction report blocking publications and
  `vm destroy -f` remove them before terminating and destroying the machine.
- Add a minimal Ubuntu, Docker, and nginx acceptance example.

## Non-goals for the first implementation

- Publishing a port from a machine without `allow_egress`.
- Hotplugging a new NIC or userspace network backend.
- Reading or changing `MachineNIC.IP`.
- Promoting subnets, gateways, address pools, DHCP, DNS, or IPAM to managed
  domain objects.
- Using `vm network export`, host veth addresses, routes, ARP, nftables, or
  global host IP forwarding.
- Publishing arbitrary managed-network addresses, Kubernetes ClusterIPs,
  MetalLB VIPs, DNS names, or services not bound on the target machine.
- Requiring QEMU Guest Agent, SSH, a guest helper, or a `vm` daemon for the
  forwarding datapath.
- Binding wildcard, physical-interface, non-loopback, or IPv6 host addresses.
- Preserving the original host client's source address inside the guest.
- Supporting SCTP, ICMP, raw Ethernet, multicast, or broadcast traffic.
- Automatically selecting a free host port.
- Making privileged host ports work when the unprivileged QEMU process cannot
  bind them.

## Target contract

Publication is available only when all of the following are true:

- the machine is in the `running` state;
- `AllowEgress` is true and its QEMU userspace backend is present as `egress`;
- the guest has configured that existing egress NIC;
- a service accepts the selected protocol and guest port on the egress NIC or
  a wildcard guest listener such as `0.0.0.0:<port>`; and
- guest firewall policy permits the connection.

The common Docker command satisfies the listener requirement because
`-p 80:80` normally publishes the container on all guest host interfaces:

```sh
vm shell web docker run -d --name nginx -p 80:80 nginx
```

The nginx image still needs to be locally cached or pullable through the same
egress NIC. Publication does not install Docker, start the service, change the
guest firewall, or claim application readiness.

A machine that does not meet the capability requirement fails before state or
QMP mutation:

```text
machine "web" has no host-provided egress NIC; port publication requires --allow-egress
```

## Proposed CLI

### Publish

The compact first-version syntax is:

```sh
vm publish 8888:web:80
```

with grammar:

```text
<host-port>:<machine>:<guest-port>[/tcp]
```

Machine resolution follows existing exact name, UUID, and unique UUID-prefix
rules. Ports must be decimal integers from 1 through 65535. TCP is the default
and only first-version protocol; spelling `/tcp` is accepted and normalized.
The command requires exactly one mapping so partial success across multiple
QMP mutations is impossible.

Successful text output prints the complete listener and target:

```text
127.0.0.1:8888 -> web:80/tcp
```

`--format json` returns the durable publication plus observed runtime state.
Publishing an identical mapping is idempotent. Reusing the same
listen-address/protocol/host-port for a different target fails without
replacing it. QEMU's actual socket bind remains authoritative because another
process or another `vm` state directory may already own the port.

The user selects the host port explicitly. In particular, a host port below
`net.ipv4.ip_unprivileged_port_start` will fail when the existing unprivileged
QEMU process cannot bind it. Running the CLI with `sudo` does not change the
credentials of that QEMU process. The error should recommend an unprivileged
port such as 8080 or 8888 rather than recommending sudo.

### List and inspect

```sh
vm publish list
vm publish list web
vm inspect web
```

Example text output:

```text
HOST            MACHINE  GUEST   PROTOCOL  DESIRED  RUNTIME
127.0.0.1:8888  web      80      tcp       present  present
127.0.0.1:8889  api      8080    tcp       present  absent
```

The host address is always shown even though it is fixed in the first version.
Users remember or discover mappings through this output, machine inspection,
stack YAML, or JSON rather than through an automatically assigned IP address.

### Unpublish

```sh
vm unpublish 8888/tcp
```

The loopback address plus protocol and host port identify a publication
globally within one state database. `unpublish` works while the target is
running or stopped. For a running target it removes the live QEMU rule before
deleting durable intent. For a stopped target it removes durable intent only.
An already absent live rule is safe to retry when ownership is otherwise
unambiguous.

### Destruction

Ordinary machine destruction fails when publications still reference it:

```text
machine "web" has published ports; run `vm unpublish 8888/tcp` or retry with `vm destroy -f web`
```

`vm destroy -f <machine>`:

1. resolves and snapshots every publication targeting the machine;
2. removes each live rule that can still be observed on the exact QEMU
   backend;
3. removes the durable publication rows;
4. applies the existing forced stop/kill behavior; and
5. destroys the machine.

The operation is journaled and retryable. It never removes a foreign host
listener merely because its port resembles stale state.

## YAML representation

Publication belongs to the machine because it uses that machine's QEMU egress
backend and does not involve a managed network:

```yaml
vms:
  web:
    image: demo/ubuntu-docker
    allow_egress: true
    publish:
      - host_port: 8888
        guest_port: 80
        protocol: tcp
```

`allow_egress: true` is mandatory when `publish` is non-empty. Strict stack
validation rejects duplicate host listeners across all VMs, unsupported
protocols, invalid ports, and publication on a machine without egress.
`stack config` emits the structured canonical form.

During `stack up`, persisted publications are included in the QEMU egress
backend at launch. Existing running machines receive missing rules dynamically.
Repeating an unchanged stack is idempotent. A host bind conflict fails with the
exact machine and mapping; it does not silently choose another port.

`stack stop` retains desired publication rows while QEMU exit removes runtime
listeners. A later `stack up` or machine `start` reapplies them. `stack down`
removes stack-owned publication rows before destroying stack-owned machines.

## Data model

Add one durable row per publication:

```go
type PortPublication struct {
    ID             string                    `json:"id"`
    MachineID      string                    `json:"machine_id"`
    ListenAddress  string                    `json:"listen_address"`
    HostPort       uint16                    `json:"host_port"`
    GuestPort      uint16                    `json:"guest_port"`
    Protocol       string                    `json:"protocol"`
    DesiredState   PublicationDesiredState   `json:"desired_state"`
    OperationState PublicationOperationState `json:"operation_state"`
    CreatedAt      time.Time                 `json:"created_at"`
    UpdatedAt      time.Time                 `json:"updated_at"`
}
```

The first migration accepts only `listen_address = '127.0.0.1'`, protocol
`tcp`, desired state `present`, and operation states `ready` or `applying`.
It enforces a foreign key to the machine UUID and uniqueness of
`(listen_address, protocol, host_port)` within the database. Runtime presence
is observed from QEMU and is not stored as durable truth.

The publication UUID is stable ownership identity. QEMU runtime identifiers
derive from the UUID or machine UUID and are bounded to QEMU identifier syntax.
The internal guest address assigned by QEMU userspace networking is not part of
the public model or persisted state.

## QEMU runtime behavior

The existing launch path emits:

```text
-netdev user,id=egress
-device <nic-model>,...,netdev=egress
```

For persisted publications, initial launch adds one `hostfwd` option per
mapping to that same netdev. Conceptually:

```text
-netdev user,id=egress,hostfwd=tcp:127.0.0.1:8888-:80
```

For a running VM, `vm publish 8888:web:80` connects to the machine's private
QMP socket, negotiates capabilities, and invokes the human-monitor command:

```text
hostfwd_add egress tcp:127.0.0.1:8888-:80
```

Removal invokes:

```text
hostfwd_remove egress tcp:127.0.0.1:8888
```

This exact add/remove behavior has been probed successfully with the repository
host's QEMU 8.2.2. Implementation must version/capability-check the monitor
commands and cover QEMU's returned error strings without making those strings
the public API.

The QMP package needs structured command arguments and response values rather
than interpolating arbitrary user-provided monitor text. Host and guest ports
are parsed and normalized before the fixed command form is built. Machine
names never enter the HMP command.

Runtime observation uses `info usernet` only behind a strict parser if QEMU
offers no typed query for host-forward state. A parse failure reports runtime
as unknown and never authorizes destructive cleanup. Desired identity remains
SQLite state; QEMU output is observation.

## Mutation and rollback

Initial publication follows an explicit operation journal:

1. Resolve the running machine and validate `AllowEgress`.
2. Normalize the mapping and check durable conflicts.
3. Insert the publication as `applying`.
4. Ask the exact QEMU process to add the forwarding rule.
5. Mark the publication `ready`.

If QEMU rejects the bind, remove the new row and return its useful conflict or
permission error. If the final database update fails after QEMU success, issue
the exact inverse QEMU command. A failed rollback leaves `applying` state for
explicit reconciliation rather than pretending the listener is absent.

Unpublication reverses the order while retaining enough journal state to retry
after QEMU exit, QMP loss, database failure, or process replacement. Every QMP
mutation revalidates the machine PID/QMP identity so a recycled path cannot
modify an unrelated process.

## Restart and reconciliation

QEMU listeners disappear whenever their owning QEMU process exits. Durable
publication intent remains.

- Machine `start` includes all `ready` desired publications in the launch
  command. Any bind conflict aborts start and leaves the machine stopped.
- Reconciliation compares SQLite intent with the exact machine's observed
  usernet rules.
- Missing rules on a running machine are drift. Repair is explicit unless the
  caller is already performing `start`, `stack up`, or the original publish.
- Foreign or malformed QEMU state is reported and left untouched.
- A stopped machine reports desired publications as runtime `absent`, which is
  expected rather than destructive drift.

No background daemon is introduced.

## Security model

- All listeners bind `127.0.0.1`; remote-host exposure is not accepted in the
  first version.
- QEMU runs with the existing unprivileged machine credentials. Publication
  adds no capabilities and never invokes sudo.
- The guest sees the connection as originating from QEMU's userspace network,
  not from the original host client address.
- `allow_egress` already grants guest-initiated host-routed egress. Publication
  does not broaden that guest capability; it adds selected host-initiated
  ingress rules to the same backend.
- Host port conflicts fail closed. The implementation never kills a process,
  deletes an unrelated socket, or retries on another port.
- HMP command construction accepts normalized integers and fixed protocol/
  address tokens only; no arbitrary monitor command is exposed by the CLI.

## Minimal acceptance example

Add `examples/port-publish/`:

```text
examples/port-publish/
  README.md
  SOURCES.md
  run.sh
  verify.sh
  vm.yaml
  web/Image.pkr.hcl
```

The Ubuntu image installs Docker plus the existing repository shell-over-vsock
contract but does not bake nginx into the guest. Its stack declares one VM on
the ordinary default managed L2 network with `allow_egress: true` and a YAML
publication for host port 8888 to guest port 80.

The executable acceptance flow is:

```sh
just build
build/bin/vm --state-dir .state stack up \
  -f examples/port-publish/vm.yaml

# Establish the imperative test baseline even though YAML supports the mapping.
build/bin/vm --state-dir .state unpublish 8888/tcp

build/bin/vm --state-dir .state shell web \
  sudo docker run -d --name nginx -p 80:80 <pinned-nginx-image> \
  sh -c '<write fixed body and exec nginx in foreground>'

build/bin/vm --state-dir .state publish 8888:web:80
curl -fsS http://127.0.0.1:8888/
```

`verify.sh` compares the complete body with `vm publish works`, verifies
`publish list` and machine inspection, confirms an adjacent unpublished port
fails, unpublishes dynamically, confirms the original curl then fails, and
checks that the YAML declaration is restored by a subsequent stack
reconciliation or stop/start cycle.

The nginx image reference and provenance are pinned in `SOURCES.md`. Teardown
removes the publication before destroying the VM and leaves no host listener or
QEMU process.

## Implementation phases

1. Extend the QMP client with structured HMP invocation and typed error/result
   handling; add live probes for `hostfwd_add`, `hostfwd_remove`, and
   `info usernet` on supported QEMU.
2. Add publication domain types, Goose migration, codec/store operations,
   uniqueness, machine reference integrity, and resolution.
3. Add `publish`, `publish list`, and `unpublish` parsing, output, completion,
   operation journals, and live QEMU mutation.
4. Add persisted publication application to QEMU start, stop/absent reporting,
   reconciliation, and failure rollback.
5. Add ordinary and forced machine-destruction behavior.
6. Add strict stack YAML validation, normalization, ownership, up/down, and
   immutable-conflict behavior.
7. Add and live-accept `examples/port-publish/`.
8. Transfer accepted contracts to `docs/`, add verification evidence to
   `docs/implementation-status.md`, and remove this TODO in the same logical
   change.

## Verification strategy

- Migration tests from every supported schema revision and downgrade tests for
  an empty publication table.
- Parser tests for valid and malformed compact mappings, protocol spelling,
  port bounds, machine names/UUID prefixes, and extra arguments.
- Store tests for listener uniqueness, machine foreign keys, stable identity,
  applying/ready transitions, and cascade prevention.
- CLI tests for missing machine, stopped/frozen machine, absent egress,
  idempotency, conflicts, JSON/text output, and completion.
- QMP tests proving fixed command construction, response parsing, QMP events,
  bind errors, missing backend errors, and no user text injection.
- QEMU launch tests for zero, one, and multiple persisted forwards on the one
  `egress` backend.
- Failure injection before/after database insert, QMP add/remove, final commit,
  QEMU exit, and rollback.
- Restart tests proving listeners disappear with QEMU and are restored from
  SQLite without changing their UUIDs.
- Cross-state-directory and foreign-process host-port conflict tests.
- Host low-port tests that produce useful unprivileged-QEMU guidance and never
  recommend sudo as a fix for the existing process.
- Machine `destroy` and `destroy -f` tests for blocking references, ordered
  unpublication, stopped machines, and retry after partial cleanup.
- Stack tests for mandatory `allow_egress`, duplicate listeners across VMs,
  normalized output, live convergence, restart, and teardown.
- Live Linux/QEMU acceptance for nginx, exact curl response, dynamic
  add/remove, loopback-only reachability, and clean process/socket teardown.
- Repository validation with `go test -race ./...`, `go vet ./...`,
  `git diff --check`, and the applicable shell syntax checks.

## Acceptance criteria

- `vm publish 8888:web:80` dynamically creates
  `127.0.0.1:8888 -> web:80/tcp` without restarting the running VM.
- The command works only for a running `allow_egress` machine and gives an
  actionable error for every unsupported target state.
- Publication does not inspect `MachineNIC.IP`, export a managed network,
  manipulate host routes/firewall state, or require privilege.
- The nginx example returns the exact expected response to host curl through a
  dynamically added publication.
- `vm unpublish 8888/tcp` removes the live listener without stopping or
  changing the VM's NICs.
- Identical publish is idempotent; conflicting host ports fail without choosing
  another port or damaging the existing mapping.
- List, inspect, and JSON output make every host port, target machine, guest
  port, protocol, desired state, and runtime observation discoverable.
- Desired publications survive stop/start and are restored on the existing
  QEMU egress backend.
- Normal destroy reports blocking mappings and `destroy -f` removes them before
  terminating and deleting the machine.
- Stack YAML supports the same behavior and teardown leaves no publication
  rows or host listeners.
- All host listeners are loopback-only and the guest never receives the
  original client source address as part of this contract.

## Known consumers

- `examples/port-publish/` is the minimal acceptance consumer.
- `examples/nico-e2e/` can expose a NodePort or an explicitly bound
  `kubectl port-forward` on a site-controller machine that already has
  `allow_egress`. Publication does not understand Kubernetes service identity
  or reach a MetalLB VIP directly.
- BMC examples may publish a Redfish listener when its BMC VM has egress and
  binds the service on that NIC.

## Risks

- QEMU exposes dynamic `hostfwd_add` and `hostfwd_remove` through HMP tunneled
  over QMP rather than a strongly typed QMP command.
- `info usernet` is human-oriented output and may vary between QEMU versions.
- Another process or state directory may bind a port after preflight and before
  QEMU, so the actual QEMU bind must remain authoritative.
- Guest services bound only to a managed-NIC address will not accept traffic
  arriving through the egress NIC.
- Guest firewall policy may reject the connection even though QEMU reports the
  host-forward rule present.
- A QEMU userspace backend has different performance and protocol behavior from
  kernel forwarding.
- Low host ports may be unavailable to the unprivileged QEMU process.
- Database and QEMU mutations cannot be one transaction and require explicit
  journal/rollback behavior.
- Runtime inspection based on HMP text must never become proof of ownership for
  destructive action without matching durable identity.

## Unresolved decisions

- Whether `vm unpublish` selects by `<host-port>/tcp`, publication UUID/name, or
  accepts both forms.
- Whether the CLI eventually accepts a structured long form in addition to
  `8888:web:80`.
- Whether UDP is added after separate timeout, fragmentation, and application
  acceptance work.
- Whether later versions allow an explicit non-loopback host listener and what
  security confirmation that requires.
- Whether publication readiness remains separate from rule presence or gains
  an optional bounded TCP-connect check.
- Whether runtime observation should use a new typed QMP capability when
  available instead of parsing `info usernet`.
- Whether an eventual backend-neutral capability name should replace the
  QEMU-shaped internal term `hostfwd` while retaining the same CLI contract.
