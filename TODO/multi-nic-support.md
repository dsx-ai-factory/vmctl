# Multi-NIC support and dual-plane example

Status: in progress

## Motivation

Machines currently have one private L2 attachment plus an optional
host-provided userspace egress NIC. Kubernetes nodes and network appliances
need multiple explicit L2 attachments. The first target topology places each
node on both:

- an `admin` plane for SSH, control APIs, provisioning, and observability; and
- a `dataplane` for workload traffic and overlays such as Calico VXLAN.

Each plane must remain an ordinary managed flat L2 network. Adding another NIC
must not imply routing, DHCP, DNS, NAT, or host-LAN attachment.

## Scope

- Allow a machine to have zero or more named managed-network attachments.
- Allow each attachment to carry its own optional IP intent.
- Preserve argument order as stable guest NIC order.
- Derive a stable, distinct MAC address per machine and attachment.
- Create and pass one TAP file descriptor per managed attachment.
- Reconcile and release every TAP independently.
- Include all attachment network names in shell completion.
- Add a runnable dual-plane example with nodes attached to `admin` and
  `dataplane`.
- Preserve `--allow-egress` as a separate host-routed NIC capability.
- Replace the stack VM's singular `network`/`ip` fields with deterministic
  ordered network attachments while migrating existing example YAML.

## Non-goals for the first implementation

- Attaching a managed NIC directly to a physical host interface or LAN.
- Multiple attachments to the same managed network.
- Multiple IPv4 or IPv6 addresses on one attachment.
- Automatically routing between attached networks.
- Requiring a particular Kubernetes CNI or overlay.
- Pretending persisted IP intent has configured an arbitrary guest.

## Proposed CLI

The preferred syntax names the attachment at the point where it is declared:

```sh
vm run --name node-1 \
  --network admin \
  --ip admin:10.80.0.11/24 \
  --network dataplane \
  --ip dataplane:10.81.0.11/24 \
  cluster/node
```

Both flags are repeatable:

```text
--network <name>
--ip <network-name>:<CIDR>
```

Rules:

- Repeating `--network` adds attachments; it does not replace the preceding
  value.
- `--ip` references a network already present in the final argument set. Flag
  ordering between `--network` and `--ip` is not semantically significant.
- A network may appear only once per machine in the first implementation.
- At most one `--ip` may be supplied for a given network in the first
  implementation.
- An IP referencing an unattached or ambiguous network is an error.
- Duplicate addresses are rejected when canonical state already assigns the
  same address on the same network.
- CIDRs are normalized before persistence.
- If no `--network` is supplied, one attachment to `default` is created for
  backward compatibility.
- The legacy unqualified `--ip <CIDR>` remains accepted only when the machine
  has exactly one managed attachment. It is rejected for multi-NIC machines
  with a message directing the caller to `--ip <network>:<CIDR>`.
- `--allow-egress` remains independent and is appended after managed network
  attachments. It is not addressable by `--ip`.

`vm create`, `vm run`, and completion must share this behavior. Help text and
error messages must show repeatable examples.

## Data model

Replace the singular machine networking fields with an ordered collection:

```go
type MachineNIC struct {
    NetworkID   string `json:"network_id"`
    NetworkName string `json:"network_name"`
    MAC         string `json:"mac"`
    IP          string `json:"ip,omitempty"`
}

type Machine struct {
    // ...
    NICs        []MachineNIC `json:"nics"`
    AllowEgress bool         `json:"allow_egress,omitempty"`
}
```

Persist both the immutable network UUID and the display name. Runtime state
must record every disposable attachment:

```go
type RuntimeNIC struct {
    NetworkID string `json:"network_id"`
    Tap       string `json:"tap"`
}

type Runtime struct {
    // ...
    NICs []RuntimeNIC `json:"nics,omitempty"`
}
```

`domain.NetworkAttachment` becomes a slice element rather than a container for
one machine-wide attachment. Open TAP and namespace files remain runtime-only
and must never be serialized.

### State migration

On read, migrate legacy `network`, `mac`, and `ip` fields into a one-element
`nics` collection. The next atomic write emits only the new representation.
Migration must be idempotent and covered with fixture tests. Existing machines
must remain resolvable and startable without manual state edits.

## Stable identity and ordering

- The QEMU PCI address is assigned by attachment order, beginning at the
  current private-NIC slot and skipping reserved device slots.
- MAC derivation includes both machine UUID and network UUID. Reordering CLI
  flags must not change a NIC's MAC once the machine is persisted.
- Clone creates a new machine UUID and therefore new MAC addresses while
  preserving network membership and IP intent.
- A stopped machine retains NIC ordering across start/stop cycles.
- Network deletion fails while any machine attachment references it.

## Host networking implementation

For every managed NIC:

1. Resolve its canonical network object.
2. Reconcile that network's bridge inside the shared rootless network
   namespace.
3. Create a per-machine/per-network TAP with a Linux-safe unique name.
4. Attach the TAP to the correct bridge and apply that network's MTU.
5. Open the TAP inside the namespace and pass its file descriptor to QEMU.
6. Pass one namespace file descriptor to QEMU so the namespace survives after
   the temporary holder exits.

QEMU receives `-netdev tap,...,fd=N` and one NIC device per managed attachment.
No host interface is discovered or selected. The host-routed egress NIC, when
requested, continues to use QEMU userspace networking in the host namespace.

The file-descriptor allocator must calculate QEMU FD numbers instead of
assuming `3` and `4`. Unit tests should operate on anonymous files and assert
the mapping, not host interface names.

## Guest configuration boundary

`--ip` remains declared intent until a guest configuration mechanism applies
it. This project should not pretend an address is active merely because it is
stored. The dual-plane example may use build-time netplan matched by stable MAC
addresses for its first iteration.

A later generic injection mechanism should consume ordered NIC metadata and
render guest configuration. It must not make multi-NIC runtime support depend
on cloud-init or a particular distribution.

## Example deliverable

Add `examples/dual-plane/` containing:

- commands to create `admin` and `dataplane` networks;
- a minimal node build definition;
- commands to launch at least two nodes on both networks;
- static example addresses on both planes;
- a verification script or documented probes proving that admin traffic and
  dataplane traffic use different guest NICs; and
- an MTU example showing a reduced dataplane underlay suitable for VXLAN.

The example should demonstrate:

```text
node-1 admin      10.80.0.11/24
node-1 dataplane  10.81.0.11/24
node-2 admin      10.80.0.12/24
node-2 dataplane  10.81.0.12/24
```

These documentation-only ranges are examples, not defaults in production
code or tests.

## Implementation phases

1. Add repeatable flag parsing and validation helpers with unit tests.
2. Introduce ordered NIC domain/runtime models and a transactional SQLite
   schema migration from the single-NIC tables.
3. Generalize network preparation, TAP lifecycle, FD passing, and QEMU device
   addressing to slices.
4. Update reconciliation, stop, destroy, clone, list output, and completion.
5. Add guest metadata plumbing while retaining the explicit configuration
   boundary.
6. Build and run the dual-plane example.
7. Update `docs/design.md` and `docs/implementation-status.md`, then remove
   this TODO file.

## Verification strategy

- Parser tests for repeated flags, arbitrary ordering, legacy single-NIC
  syntax, duplicates, and unattached IP names.
- SQLite schema migration tests starting from the accepted single-NIC schema.
- Stable MAC tests across reload/restart and distinct MAC tests across NICs and
  clones.
- QEMU command tests for ordered NICs, calculated FD numbers, PCI addresses,
  and optional egress.
- Network manager tests using injected anonymous file descriptors and fake
  command runners; no real host interface names or addresses in unit tests.
- Reconciliation tests proving that stale multi-TAP runtime state is cleaned.
- Live rootless integration test with two bridges and one VM attached to both.
- End-to-end example probes between two nodes on each plane.
- Full `go test -race ./...`, `go vet ./...`, and `git diff --check`.

## Acceptance criteria

- A machine launched with two `--network` flags has two managed guest NICs,
  each connected to the requested L2 segment.
- Named `--ip` values are validated and persisted against the correct NIC.
- Existing one-network state and CLI invocations continue to work.
- Start, stop, freeze, unfreeze, clone, destroy, and reconciliation work for
  multi-NIC machines.
- `--allow-egress` works alongside two managed NICs without selecting a host
  interface.
- The dual-plane example proves isolation and connectivity on both planes.
- No test or production code contains workstation-specific interface names,
  routes, or DNS addresses.

## Risks

- PCI address collisions as more device types are added.
- File-descriptor lifecycle leaks across failed launches.
- Ambiguous semantics if the same network is attached twice.
- Misleading IP state until generic guest injection exists.
- MTU mismatch between a dataplane underlay and guest overlay.
- Destructive schema migration if legacy columns are removed before the new
  NIC rows are populated and verified in the same transaction.

## Unresolved decisions

- Whether `vm list` shows all NICs inline or delegates detail to a future
  `vm inspect` command.
- Whether multiple addresses per NIC enter this project or a later IP model.
- Whether profiles can declare named NIC roles and preferred ordering.
- Whether network names may be renamed after attachment or remain immutable.
- Whether IP collision detection is strict canonical intent or advisory when
  DHCP/external configuration owns addressing.

## Known consumers

- `TODO/dpu-emulation.md` needs ordered host-facing, fabric, and admin-plane
  NICs plus stable per-attachment identity.
- `TODO/kubernetes-3-node-example.md` uses separate admin and Calico VXLAN
  dataplane attachments.
