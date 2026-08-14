# Export managed networks to external processes

Status: planned

## Motivation

Services such as DHCP, PXE, DNS, routing, provisioning, and packet capture may
run outside a VM. A service process still needs to be a real Ethernet peer on
the same managed flat L2 segment as the VMs. An ordinary TCP or UDP port
forward is insufficient for protocols such as DHCP and PXE that begin with L2
broadcast traffic.

The generic feature is a network export:

```text
external process namespace
           │
        veth peer
           │
   pinned vm network namespace
           │
       Linux bridge ── VM TAP interfaces
```

Kubernetes and Multus are one consumer of this feature, not part of its core
contract. A separate adapter may move an exported veth peer into a pod network
namespace. `vm` must not contain Multus-specific lifecycle, annotations, API
objects, or installation assumptions.

## Scope

- Give every materialized managed network its own pinned user and network
  namespaces.
- Name namespace pins predictably from a magic `vmnet-` prefix, a sanitized
  network name, and an immutable network UUID prefix.
- Add `vm network export <network>` to create a veth endpoint on a named
  managed bridge for use by an external process.
- Add commands to inspect, list, verify, and remove exports.
- Keep an exported network materialized without a QEMU process or daemon.
- Let a privileged external adapter move the exported peer into another
  process or container network namespace.
- Track active networks and destroyed-network tombstones in canonical state.
- Reconcile pinned namespaces and veth exports against canonical state and
  verified live runtime resources.
- Add `vm network ls` as an alias for `vm network list`, with runtime status,
  and add `--all` to include destroyed-network history.
- Preserve transactional SQLite state changes and rootless VM operation.
- Provide a separate example adapter and MicroK8s/Multus PXE demonstration.

## Non-goals for the first implementation

- Running a `vm` daemon, network daemon, or namespace-holder process.
- Teaching `vm` how to call Kubernetes, install Multus, or apply manifests.
- Moving an export into an arbitrary target namespace from the ordinary
  unprivileged `vm network export` command.
- Making Kubernetes Services, `hostPort`, or `hostNetwork` carry Ethernet
  broadcasts from a managed bridge.
- Exporting one L2 segment across multiple physical hosts.
- Connecting a managed bridge directly to a physical host interface or Wi-Fi
  device.
- Automatically assigning an IP address to an external endpoint.
- Treating `--allow-egress` as a bridge export.
- Applying Kubernetes NetworkPolicy to an exported secondary interface.
- Keeping an unlimited permanent audit log of every destroyed network.

## Proposed CLI

### Network inventory

`ls` and `list` are equivalent:

```sh
vm network ls
vm network list
vm network ls --all
vm network inspect <network>
```

The default listing shows active canonical networks and their observed runtime
status:

```text
ID        NAME          STATE   RUNTIME       EXPORTS  MTU
2f41a9c3  default       active  materialized  1        1500
883d2aa1  provisioning  active  absent        0        1500
```

`--all` also shows tombstoned networks:

```text
ID        NAME     STATE      RUNTIME  EXPORTS  MTU
91ad0012  default  destroyed  stale    0        1500
```

Human output may abbreviate UUIDs. Machine-readable output always carries the
complete UUID. `inspect` reports the canonical network, pin names and paths,
namespace identity, bridge, current exports, consumers, and any reconciliation
warning.

### Creating an export

The basic command creates one veth pair and prints a handoff description:

```sh
vm network export default
```

Example human output:

```text
ID        4c8e6290-6e7c-49bb-b699-4da98b7ca791
NETWORK   default (2f41a9c3)
PEER      vmx4c8e6290
NETNS     /run/user/1000/vm/netns/vmnet-default-2f41a9c3
MTU       1500
```

The export operation:

1. Resolves the network by exact name, UUID, or unique UUID prefix.
2. Materializes and pins that network's namespaces and bridge if absent.
3. Creates a veth pair inside the pinned namespace.
4. Attaches one end to the managed bridge and leaves the peer unattached for
   handoff to an external consumer.
5. Atomically records the export and prints its immutable identity.

Useful forms:

```sh
vm network export default --name pxe
vm network export default --format json
vm network exports default
vm network export inspect <export>
vm network export check <export>
vm network unexport <export>
```

Rules:

- An omitted `--name` creates a unique export.
- A user-supplied name is unique within its network and makes repeated setup
  scripts easier to reconcile.
- Repeating a named export returns the existing healthy export. It fails if
  the existing export conflicts or is unhealthy; it never silently replaces
  a live link.
- `--format json` is the stable handoff format for adapters and includes full
  network/export UUIDs, namespace paths and identities, peer name, and MTU.
- `unexport` accepts an exact name, full UUID, or unique UUID prefix and is
  idempotent when the recorded export is already absent.
- Removing an export does not destroy its canonical network.
- Export names and veth names are not IP addresses and do not imply IPAM.

The verb `export` means “make a bridge endpoint available for handoff.” It
does not mean “move this interface into a caller-selected PID namespace.”
That privileged step belongs to the consumer adapter.

### Cleanup

```sh
vm network reconcile
vm network prune
```

Normal network and lifecycle commands perform safe reconciliation. The
explicit command shows its decisions. `prune` removes only runtime objects
proven stale; it does not remove active networks or erase history.

Destroy remains conservative:

```sh
vm network destroy <network>
```

It fails while a machine or live export references the network. A future
`--force` may remove exports only after its destructive behavior is designed
separately.

## Data model

Canonical state retains active networks and adds bounded tombstones:

```go
type Network struct {
    ID        string    `json:"id"`
    Name      string    `json:"name"`
    Bridge    string    `json:"bridge"`
    MTU       int       `json:"mtu"`
    CreatedAt time.Time `json:"created_at"`
}

type NetworkTombstone struct {
    ID          string    `json:"id"`
    Name        string    `json:"name"`
    Bridge      string    `json:"bridge"`
    MTU         int       `json:"mtu"`
    CreatedAt   time.Time `json:"created_at"`
    DestroyedAt time.Time `json:"destroyed_at"`
}
```

Exports are desired external endpoints and survive individual consumer
process restarts until explicitly removed:

```go
type NetworkExport struct {
    ID        string    `json:"id"`
    Name      string    `json:"name,omitempty"`
    NetworkID string    `json:"network_id"`
    Peer      string    `json:"peer"`
    BridgeEnd string    `json:"bridge_end"`
    CreatedAt time.Time `json:"created_at"`
}
```

Persisting the export allows a failed CNI `DEL`, killed adapter, or reboot to
be reconciled without guessing ownership from an interface name. Kernel link
and namespace identities remain observed runtime data. The state records
intent and immutable identifiers, not PIDs.

Consumer-specific fields such as Kubernetes pod names, container IDs, Multus
resources, and target namespace paths do not enter canonical `vm` state. An
adapter may keep its own disposable attachment registry keyed by export UUID.

### Network history policy

Destroy moves a network from the active collection to tombstones in the same
atomic state transaction. A tombstone exists to make post-crash runtime
cleanup safe, distinguish network reincarnations with the same display name,
and explain stale pins in `network ls --all`.

History is bounded by a documented count or age policy. Automatic expiry is
allowed only after no matching namespace pin, bridge, veth, machine, export,
or adapter attachment remains. A later explicit history-pruning command may
be added; `vm network prune` does not erase tombstones in the first version.

## Namespace identity and pin naming

Each canonical network receives its own rootless user/network namespace pair.
The human-readable pin stem is:

```text
vmnet-<sanitized-network-name>-<uuid-prefix>
```

For example:

```text
vmnet-default-2f41a9c3
vmnet-provisioning-883d2aa1
```

`vmnet-` is the magic ownership prefix. The network name aids inspection. The
UUID prefix prevents a stale pin from being mistaken for a newly created
network that reuses the same display name. The complete UUID remains in state
and pin metadata; filenames alone are never authoritative.

Pins live below the current user's runtime directory rather than assuming
permission to write `/run/netns`:

```text
$XDG_RUNTIME_DIR/vm/userns/<pin-stem>
$XDG_RUNTIME_DIR/vm/netns/<pin-stem>
```

The actual paths come from the configured runtime directory. Production code
and tests must not hard-code a UID, username, home, or workstation path.

Both namespace handles are pinned because management of a rootless bridge may
require entering its owning user namespace as well as its network namespace.
The implementation opens descriptors and validates namespace device/inode
identity; it does not trust a PID or filename alone.

### No process-based retention

Namespace bind mounts are the only accepted retention design for this feature.
There is no fallback namespace-holder process. The feasibility prototype must
prove that the supported host can:

- create the rootless user/network namespace pair;
- pin both namespace handles from the unprivileged workflow;
- reopen and enter them in later `vm` processes;
- let QEMU use TAP file descriptors from one or more pinned namespaces;
- let an explicitly privileged adapter manipulate the exported veth peer; and
- unpin both handles deterministically.

If host kernel, mount propagation, or AppArmor policy prevents safe pinning,
implementation pauses for a design decision. It must not silently add a
keeper process or daemon.

## Network lifecycle and reconciliation

One namespace per network makes runtime ownership and cleanup local. Starting
a VM materializes only its attached networks. Multi-NIC QEMU opens TAPs from
each relevant namespace and retains the required descriptors independently.

Reconciliation classifies every `vmnet-` pin:

- Active UUID with live machines or exports: validate and retain.
- Active UUID without consumers: safely unpin and let disposable bridge state
  disappear; rematerialize on demand.
- Tombstoned UUID without consumers: remove its links and pins.
- Tombstoned UUID with a verified live attachment: report an invariant error
  and require the attachment to be resolved before cleanup.
- Unknown UUID or invalid metadata: report it as suspicious and leave it
  untouched unless an explicit, identity-verifying cleanup path is used.
- Active network without pins: valid absent runtime; materialize on demand.
- Pin whose namespace identity does not match recorded metadata: never enter
  or unmount it automatically.

Network destruction is crash-safe:

1. Verify there are no machine or export references.
2. Atomically move the canonical network into tombstone history.
3. Remove its bridge and unpin its namespaces.
4. If runtime cleanup fails, leave the tombstone so later reconciliation can
   recognize and finish removing the stale resources.

An export holds the network materialized even before any VM starts. When the
last export is removed, the namespace remains only if a running VM has an open
resource in it. Otherwise it is unpinned and reconstructed from canonical
state on the next use.

## External adapter contract

The JSON result from `vm network export` is the generic integration boundary.
An adapter is responsible for:

1. Requesting or resolving a named export.
2. Opening and validating the pinned user/network namespace handles.
3. Moving the peer into the consumer's target network namespace.
4. Renaming it, applying the exported MTU, and setting it up.
5. Remembering the consumer-to-export relationship.
6. Returning or deleting the peer and invoking `vm network unexport` when the
   consumer attachment is removed.

The first adapter may be a small CNI executable invoked by Multus. It converts
CNI `ADD`, `CHECK`, and `DEL` into the generic export lifecycle. The adapter,
not `vm`, owns Kubernetes container IDs, pod network namespaces, interface
names such as `net1`, CNI result JSON, and retry behavior.

The adapter is privileged because Kubernetes CNI manipulates pod network
namespaces. It must not infer a user from `$HOME`, `SUDO_USER`, a directory
scan, or the first QEMU process. Root-controlled configuration selects an
allowlisted numeric owner UID, runtime/state paths, and canonical network UUID.

Multus then remains ordinary orchestration:

```text
Multus ── invokes adapter ── consumes vm export ── pod net1
vm CLI ───────────────────── owns bridge/export ── VM TAPs
```

## State and locking

Network, tombstone, and export mutations use the existing process lock and
atomic JSON replacement. Export creation must not print success until both
kernel setup and durable intent are consistent. Failures unwind a newly
created veth and newly pinned namespaces in reverse order.

Lock ordering between canonical state, namespace materialization, and adapter
state must be documented. The design must tolerate concurrent `vm run`,
`network export`, `unexport`, `network destroy`, reconciliation, and CNI calls
without deadlocks or partially stealing an endpoint.

Because a privileged adapter may interact with unprivileged user state:

- it must not create root-owned files in the user's canonical state directory;
- it should invoke a narrowly scoped library/helper contract rather than run
  arbitrary user-controlled commands;
- path traversal and symlink substitution must be prevented with descriptor-
  relative operations and ownership checks; and
- state and runtime identity must be revalidated after acquiring locks.

## Privilege and security boundary

`vm network export` remains rootless and cannot target arbitrary processes.
It creates only links owned by the selected managed network. The ordinary CLI
accepts no PID, `/proc/.../ns/net` path, host interface, bridge name, command,
or foreign state directory for this operation.

An optional consumer adapter has a separate security boundary:

- installation is explicit and root-owned;
- workload-controlled input cannot select an arbitrary host user, bridge,
  process, namespace pin, or state directory;
- the target namespace comes only from the consumer runtime's trusted
  protocol and is held by descriptor during use;
- export and network identities are complete UUIDs in adapter configuration;
- interface names are derived or strictly validated to Linux limits;
- commands avoid a shell; and
- failures cannot delete an interface not proven to belong to the selected
  export.

An external process connected to the L2 segment can sniff and spoof Ethernet,
ARP, DHCP, IPv6 router advertisements, and PXE content. This is intentional
connectivity, not a security boundary. Kubernetes NetworkPolicy may not govern
a secondary exported interface.

## PXE service example

Add `examples/kubernetes-pxe/` after the generic export is accepted. It should
contain:

- explicit MicroK8s and Multus prerequisites;
- the separate CNI adapter installation and root-controlled configuration;
- a `NetworkAttachmentDefinition` using the adapter;
- a pinned or reproducibly built DHCP/PXE service image;
- a pod with normal `eth0` management and exported `net1` provisioning;
- DHCP bound only to `net1`;
- a static service address on the provisioning segment;
- a blank workload VM using network-first boot; and
- packet-level verification of DHCP discovery, lease issuance, boot-file
  selection, and TFTP or HTTP kernel/initrd retrieval.

The pod is node-local and pinned to the host owning the `vm` state. Generated
configuration may contain the selected node name, UID, and absolute paths, but
portable source and tests must not contain developer-machine values.

## Interaction with planned features

- Multi-NIC support lets VMs consume several independently pinned network
  namespaces and lets services receive separate admin, provisioning, or
  dataplane exports.
- YAML stack support may declare named exports in the future, but Kubernetes
  objects remain outside `vm stack up` unless separately designed.
- The three-node Kubernetes example runs Kubernetes inside VMs and is distinct
  from attaching a host MicroK8s pod to a VM network.
- Point-to-point and DPU networks may reuse the export abstraction only after
  their endpoint-count and ownership rules are defined.
- BMC and control-service networks are likely consumers of exports.

## Implementation phases

1. Prototype rootless user/net namespace bind-mount pinning, later reopening,
   veth creation, privileged peer movement, DHCP broadcast, and deterministic
   unpinning on the supported Ubuntu host.
2. Refactor the existing shared process-retained namespace into one pinned
   namespace pair per canonical network, updating QEMU TAP acquisition.
3. Add network tombstones, `network ls`, `--all`, `inspect`, runtime status,
   and reconciliation tests.
4. Add the canonical export model and rootless `export`, `exports`, `inspect`,
   `check`, and `unexport` commands.
5. Add crash-safe reconciliation and explicit runtime pruning for pins,
   bridges, veths, exports, and tombstones.
6. Define and implement the generic machine-readable export handoff contract.
7. Build the separate CNI adapter and test CNI `ADD`, `CHECK`, and `DEL` with
   Multus on single-node MicroK8s.
8. Build and verify the Kubernetes PXE example.
9. Complete a privilege threat-model review, transfer durable contracts to
   `docs/`, update implementation status, and remove this TODO file.

## Verification strategy

- Namespace-pin tests cover create, reopen, identity verification, unpin,
  reboot-cleared runtime, stale pins, and recreated network names.
- A host feasibility test proves pinning without any holder process or daemon.
- State migration tests add empty tombstone/export collections without
  changing existing networks or machines.
- CLI tests cover `ls`/`list` equivalence, `--all`, exact and prefix matching,
  named and anonymous exports, JSON output, inspection, checks, and idempotent
  removal.
- Export tests prove unique veth names, bridge membership, MTU propagation,
  atomic state, and reverse cleanup at every injected failure point.
- Reconciliation tests cover active, absent, tombstoned, unknown, mismatched,
  and partially deleted runtime resources.
- Destruction tests prove the tombstone is committed before cleanup and later
  reconciliation completes cleanup after a simulated crash.
- Concurrent subprocess tests exercise `run`, `export`, `unexport`, `destroy`,
  and reconcile under the state lock and race detector.
- Multi-NIC QEMU tests prove TAP descriptors from different pinned namespaces
  remain live and ordered.
- CNI adapter tests prove idempotent `ADD`, `CHECK`, and `DEL`, missing pod
  namespaces, retries, clean stdout, and no root-owned canonical state files.
- Live MicroK8s testing proves a pod retains its primary CNI while raw Ethernet
  broadcast and unicast work through the exported secondary interface.
- PXE testing proves DHCP and boot traffic remain inside the managed network
  and never reach host Wi-Fi, VPN, or physical LAN interfaces.
- Core tests and fixtures contain no workstation-specific interface, username,
  UID, path, route, DNS address, or Kubernetes node name.
- Run `go test -race ./...`, `go vet ./...`, `git diff --check`, and the full
  live example verification.

## Acceptance criteria

- `vm network export <network>` creates a uniquely identified veth endpoint on
  the selected managed L2 bridge and emits a stable machine-readable handoff.
- An exported network remains materialized before the first VM starts and
  after the last VM stops, without a daemon or holder process.
- A privileged external adapter can move the exported peer into a process or
  pod namespace while `vm` remains unaware of that consumer technology.
- `vm network ls` and `list` agree; `--all` shows bounded destroyed-network
  history and observed stale runtime state.
- Destroying and recreating a network with the same display name cannot reuse
  or enter its old namespace pins.
- Destroy records a tombstone before runtime cleanup, and reconciliation can
  safely finish cleanup after a crash.
- Unknown or identity-mismatched namespace pins are reported rather than
  automatically entered or removed.
- Export creation/removal and reconciliation are idempotent and do not corrupt
  canonical SQLite state or leak verified stale namespaces and veths.
- Existing single- and multi-NIC VM behavior remains rootless and works across
  independently pinned per-network namespaces.
- A MicroK8s PXE pod receives a secondary interface through a separate adapter,
  answers a blank VM's DHCP request, and serves its PXE boot artifacts.
- No `vm` core package imports Kubernetes, Multus, or CNI-specific behavior.
- No implementation path introduces a daemon or namespace-holder process.

## Risks

- Unprivileged namespace bind mounting or reopening may be blocked by a
  supported kernel, mount-propagation setup, or AppArmor profile.
- Moving veth peers between namespaces owned by different user namespaces may
  vary across supported kernels and security policies.
- A pin bind mount can leak if crashes occur between kernel mutation and state
  updates; reconciliation must identify ownership without trusting filenames.
- Per-network namespaces require QEMU multi-NIC handling to coordinate TAPs
  and descriptors from multiple namespace owners.
- A privileged adapter can become a confused deputy if it trusts user-writable
  paths or workload-controlled network identities.
- Concurrent CLI and CNI operations can race over export ownership, last-user
  unpinning, and network destruction.
- Secondary pod interfaces may bypass NetworkPolicy and permit DHCP, ARP, RA,
  DNS, or PXE spoofing.
- Incorrect DHCP binding could affect the Kubernetes primary network or a host
  LAN.
- Tombstone history can grow without a safe, bounded retention policy.

## Unresolved decisions

- The exact pin implementation and whether both user and network namespaces
  require bind-mounted handles on every supported host.
- The pin UUID-prefix length and collision handling. Full UUID metadata remains
  authoritative regardless of the display prefix.
- The bounded tombstone retention count or duration and future explicit
  history-pruning UX.
- Whether a named export is durable desired state across reboot or is marked
  absent and rematerialized only when its consumer asks again.
- Whether `unexport` is the final removal spelling or should become
  `vm network export remove <export>` for command-family consistency.
- Whether an external adapter moves the existing peer, recreates it from the
  export identity after reboot, or requests a short-lived handoff token.
- The safest IPC/library boundary between a privileged adapter and rootless
  export state without introducing a daemon.
- Whether the first CNI adapter is maintained in this repository or as a
  separate package consuming the documented JSON contract.
- Which DHCP/PXE implementation is used in the MicroK8s example.

## Known consumers

- Host MicroK8s-managed DHCP, PXE, DNS, and provisioning services.
- Local non-Kubernetes control services that need full L2 connectivity.
- Future BMC, Redfish, DPU, packet-capture, and DHCP-relay lab components.
