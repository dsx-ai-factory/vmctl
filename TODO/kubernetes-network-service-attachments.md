# Export managed networks to the host

Status: implemented; pending privileged host and Multus live acceptance

## Motivation

Services such as DHCP, PXE, DNS, provisioning, and packet capture sometimes
run in a host process or a node-local Kubernetes pod while their clients run
in VMs. These services need a real Ethernet attachment to a managed VM bridge;
ordinary TCP or UDP forwarding cannot carry protocols that begin with L2
broadcast traffic.

The generic feature publishes one stable host-side veth for a managed network:

```text
VM network namespace                         initial host network namespace

VM TAPs ── managed bridge ── veth end  ═════  exported host veth
                                                     │
                                      host process, bridge, OVS, or Multus
```

This is a host-network export, not a Kubernetes integration. Stock Multus
plugins can consume the published interface: `host-device` may move it into
one pod, or an operator may attach it to a host bridge/OVS used by the normal
bridge plugin. `vm` does not ship a CNI plugin, helper binary, daemon, or
Kubernetes-facing adapter.

## Scope

- Add one durable export identity per managed network.
- Add `vm network export <network>` to publish a stable veth in the initial host
  network namespace without stopping attached VMs.
- Add `vm network hide <network>` to withdraw the host veth while preserving
  its identity and the managed network.
- Keep desired export state in SQLite and treat kernel interfaces and
  namespaces as observed, disposable runtime state.
- Detect drift, including the normal loss of runtime links on reboot.
- Warn during `vm stack up` when a previously visible export is absent, while
  allowing the stack to start normally.
- Make export and hide idempotent and safe to retry after partial failure.
- Attempt the operation as invoked, clearly report missing host-network
  privilege, and let the user explicitly retry the same `vm` binary with
  `sudo`.
- Document stock Multus `host-device` and bridge/OVS consumption patterns.

## Non-goals for the first implementation

- A `vm` daemon, privileged service, setuid executable, or separate helper.
- A custom CNI plugin or Multus-facing adapter.
- Calling Kubernetes, installing Multus, or applying Kubernetes manifests.
- Automatically invoking `sudo` or otherwise escalating privilege.
- Moving an interface directly into a pod namespace.
- Sharing one direct `host-device` export among multiple pods concurrently.
- Assigning an IP address or providing IPAM for the exported endpoint.
- Exporting an L2 segment across multiple physical hosts.
- Attaching arbitrary physical host interfaces to managed networks.
- Applying Kubernetes NetworkPolicy to an exported secondary interface.

## Proposed CLI

### Publish or repair an export

```sh
vm network export provisioning
```

The operation:

1. Resolves the managed network by name, UUID, or unique UUID prefix.
2. Loads or creates its single durable export identity in SQLite.
3. Observes the expected bridge-side and host-side veths.
4. If they are healthy, reports the existing export without changing it.
5. If they are absent, creates the pair, attaches the VM-side end to the
   managed bridge, and publishes the peer in the initial host network
   namespace.
6. Records completion and prints the stable interface name, MAC, MTU, and
   observed state.

Publishing a veth in the initial host network namespace requires
`CAP_NET_ADMIN` there. The CLI first attempts the requested operation and
never invokes `sudo` itself. An unprivileged failure is rolled back and shown
without wrapping the useful kernel error in excessive punctuation:

```text
export network "provisioning" failed to publish host veth: operation not permitted
this action requires CAP_NET_ADMIN in the host network namespace
retry with: sudo vm network export provisioning
```

The same executable handles both unprivileged and privileged invocations. It
must retain the invoking user's selected state directory and must not leave
root-owned database, WAL, lock, configuration, or runtime files in it.

Exporting is live-safe: adding a port to the existing bridge does not restart
or pause running VMs. A direct `host-device` consumer may move the host peer
out of the initial namespace; that is an attached observation, not a missing
or broken export.

### Withdraw an export

```sh
vm network hide provisioning
```

`hide` removes the published veth and sets desired state to `hidden`. It does
not destroy the managed network, disconnect VM TAPs, or discard the export's
stable name and MAC. A later `vm network export provisioning` restores the same
identity.

If the host peer appears to be owned by a live direct consumer, `hide` refuses
instead of pulling the interface from that consumer. Withdrawing host links
requires the same host-network privilege and follows the same explicit retry
model.

### Inspect and reconcile

```sh
vm network list
vm network inspect provisioning
vm network reconcile
```

Human output distinguishes durable intent from observation:

```text
NAME          EXPORT   RUNTIME  HOST IFACE       MAC
provisioning  visible  absent   vmx-4c8e6290     02:76:6d:4c:8e:62
```

`inspect` and machine-readable output include the export UUID, stable
interface names and MAC, MTU, desired state, observed state, and an actionable
drift message. Unprivileged reconciliation detects and reports drift but does
not elevate or make host-network changes.

## Data model

Add a Goose migration for a single export row per network:

```sql
CREATE TABLE network_exports (
    id                 TEXT PRIMARY KEY,
    network_id         TEXT NOT NULL UNIQUE REFERENCES networks(id),
    host_interface     TEXT NOT NULL UNIQUE,
    network_interface  TEXT NOT NULL UNIQUE,
    host_mac           TEXT NOT NULL UNIQUE,
    mtu                INTEGER NOT NULL,
    desired_state      TEXT NOT NULL CHECK (desired_state IN ('visible', 'hidden')),
    operation_state    TEXT NOT NULL CHECK (operation_state IN ('ready', 'applying')),
    created_at         TEXT NOT NULL,
    updated_at         TEXT NOT NULL
);
```

Exact column types and foreign-key spelling should match the existing schema.
The contract is:

- the export UUID, interface names, locally administered MAC, MTU, and desired
  state are durable intent;
- the host interface's presence, namespace, link identity, bridge membership,
  and operational state are observations and are not treated as durable truth;
- one export per network avoids accidental L2 loops and ambiguous ownership;
- `operation_state` journals a mutation so recovery can distinguish an
  interrupted operation from ordinary reboot drift; and
- a failed initial publish must not leave unintended `visible` intent.

Interface names are derived from the immutable export UUID and fit Linux's
name limit. Their full values, rather than a fresh derivation algorithm, are
persisted so future implementation changes cannot rename an existing export.
The stable MAC is locally administered and collision-checked before commit.

## Drift and reboot behavior

SQLite stores desired state; Linux stores the current realization. They are
expected to disagree after reboot because veths and unpinned network runtime
do not survive it.

The required sequence is:

1. The user runs `vm stack up`.
2. The user runs `vm network export provisioning`; SQLite records `visible` and the
   host veth is present.
3. The host reboots; SQLite still says `visible`, but the runtime veth is gone.
4. The user runs `vm stack up` again; the stack and internal VM networking
   start normally.
5. The command emits one warning:

```text
warning: network "provisioning" was exported but its host veth is absent; run `vm network export provisioning` to repair it
```

`stack up` must not silently recreate the host veth, invoke `sudo`, fail the
stack, or repeat the warning once per VM. `vm network export provisioning` is
the explicit, idempotent repair and restores the recorded interface name,
MAC, and MTU.

Reconciliation classifies observations as:

- `present`: expected links exist with the expected identity and attachment;
- `attached`: the direct-consumer peer is absent from the host namespace but
  can be safely identified as moved to a live consumer;
- `absent`: expected runtime is missing, including after reboot;
- `partial`: only part of the expected topology exists; and
- `conflict`: a foreign or identity-mismatched interface occupies a recorded
  name.

Automatic cleanup or repair is allowed only for resources whose ownership can
be proven. Conflicts are reported and left untouched.

## Privilege and security boundary

The rootless VM dataplane remains rootless. Only mutation of the initial host
network namespace is privileged. The implementation should minimize the
privileged section inside the existing `vm` executable and avoid accepting
arbitrary PIDs, namespace paths, interface names, commands, or host bridges
from the user-facing export operation.

Under `sudo`, state-path selection must be explicit and validated. The command
must preserve the original user's ownership and must not discover state by
scanning home directories or selecting a running QEMU process. State locks and
database records are acquired as the owning user where possible; kernel
mutation occurs only after revalidating the recorded network and export
identity.

An exported L2 interface can sniff or spoof Ethernet, ARP, DHCP, IPv6 router
advertisements, DNS, and PXE traffic. This is intentional connectivity, not a
security boundary. Operators are responsible for restricting which host
process, bridge, OVS instance, or pod receives it.

## Multus usage

For a single pod, a stock `host-device` NetworkAttachmentDefinition selects
the published host veth by its stable interface name or MAC. The plugin moves
that interface into the pod and returns it on CNI deletion. While attached,
the export serves that pod only.

For multiple pods, the operator attaches the exported peer to a host
bridge/OVS instance and uses the corresponding stock CNI plugin to create one
pod-side veth per attachment. That fanout and its lifecycle belong outside
`vm`.

Examples must use generated or inspected interface identity rather than a
developer-specific device, username, UID, path, or Kubernetes node name.

## Implementation phases

1. Add the Goose migration, domain model, SQLite queries, and migration tests.
2. Add deterministic interface identity and runtime observation behind a
   Linux-network backend that can be faked in tests.
3. Implement the live-safe, idempotent export and hide transactions, including
   rollback, operation journaling, privilege errors, and state ownership under
   `sudo`.
4. Add list, inspect, and reconcile reporting for present, attached, absent,
   partial, and conflicting runtime.
5. Integrate one deduplicated drift warning into `stack up` without changing
   stack success or attempting repair.
6. Add stock Multus `host-device` and host bridge/OVS examples and validate the
   node-local flow on the supported host.
7. Transfer durable behavior to `docs/`, update
   `docs/implementation-status.md`, and remove this TODO after acceptance.

## Verification strategy

- Migration tests cover upgrade from every supported schema revision and
  verify one export per network.
- Model tests cover stable names, locally administered MACs, collision
  handling, and persisted identity across hide/export cycles.
- Backend tests inject failures after every kernel mutation and prove rollback
  leaves neither foreign links nor incorrect desired state.
- CLI tests cover export, hide, exact and prefix resolution, idempotency, JSON
  output, and the exact privilege guidance.
- Live tests export a network while its VMs are running and prove existing
  connectivity is uninterrupted.
- Drift tests delete either or both veth ends and cover present, attached,
  absent, partial, conflict, and interrupted-operation recovery.
- Reboot simulation retains SQLite, clears observed runtime, brings the stack
  up successfully, emits one repair warning, and verifies explicit export
  recreates the same interface name, MAC, and MTU.
- Ownership tests run the privileged path with a non-root-owned state
  directory and verify no database, WAL, lock, config, or runtime file becomes
  root-owned.
- Live Multus tests verify stock `host-device` can attach the exported veth to
  one pod and return it on deletion. A bridge/OVS example verifies multi-pod
  fanout separately.
- Run `go test -race ./...`, `go vet ./...`, `git diff --check`, and the live
  example verification.

## Acceptance criteria

- `vm network export <network>` publishes exactly one stable host veth for that
  managed network while attached VMs remain live.
- Repeating export is idempotent and repairing absent runtime preserves the
  persisted interface name, MAC, and MTU.
- An unprivileged publish failure is cleanly rolled back and tells the user to
  run `sudo vm network export <network>` with the agreed concise error style.
- The privileged path uses the same `vm` executable and leaves user state
  owned by the invoking user.
- `vm network hide <network>` withdraws host access without disrupting VM-to-
  VM networking and preserves the export identity for later reuse.
- After reboot, `vm stack up` succeeds and warns once that a previously
  exported network is absent, including the exact repair command.
- Desired and observed state are separately inspectable, and drift repair
  never silently replaces an unverified foreign interface.
- Stock Multus `host-device` can attach one export to one node-local pod with
  no custom adapter or additional `vm` binary.
- Existing single- and multi-NIC VM behavior remains rootless.
- No implementation path introduces a daemon, holder process, custom CNI
  plugin, automatic elevation, or Kubernetes dependency in core packages.

## Risks

- Linux capability and user-namespace rules vary across kernels and security
  policies; failures must name the actual operation that was denied.
- A crash between SQLite and kernel mutations can leave partial topology;
  operation journaling and identity checks must make retries safe.
- A veth moved by `host-device` is absent from the initial namespace but is
  not necessarily broken; incorrectly classifying it could cause duplicate
  interfaces or disrupt a pod.
- Running through `sudo` can accidentally create root-owned SQLite side files
  unless ownership is deliberately preserved.
- Connecting an export to a second host bridge can create an L2 loop.
- Secondary pod interfaces may bypass NetworkPolicy and permit DHCP, ARP, RA,
  DNS, or PXE spoofing.

## Unresolved decisions

- How to distinguish a peer currently moved into a live pod from a genuinely
  missing peer without depending on Kubernetes APIs.
- Whether a later fanout example should fully automate a Linux bridge or OVS
  setup; the first checked-in example intentionally uses direct host-device.

## Known consumers

- Node-local Kubernetes DHCP, PXE, DNS, and provisioning services.
- Local non-Kubernetes control services that need full L2 connectivity.
- Future BMC, Redfish, DPU, packet-capture, and DHCP-relay lab components.
