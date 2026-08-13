# Kubernetes service attachments to managed networks

Status: planned

## Motivation

Services such as DHCP, PXE, DNS, routing, packet capture, and provisioning may
be easier to operate as Kubernetes pods than as dedicated VMs. A pod providing
one of these services must be a real Ethernet peer on the same managed flat L2
network as the VMs. Ordinary Kubernetes Services, `hostPort`, and
`hostNetwork` expose host or pod IP connectivity; they do not place a pod on a
rootless `vm` bridge and cannot deliver that bridge's DHCP broadcasts.

The first target is a single-node MicroK8s installation on the same Linux host
as `vm`. A PXE pod keeps its ordinary Kubernetes interface for management and
receives a second interface on the selected `vm` network:

```text
PXE pod
  eth0 ── ordinary Kubernetes CNI
  net1 ── veth ── rootless vm bridge ── VM TAP interfaces
```

This requires an explicit integration boundary. Managed bridges live in a
per-user user/network namespace and are intentionally invisible in the host
network namespace where Kubernetes invokes CNI plugins.

## Scope

- Add a privileged CNI integration that can attach a pod network namespace to
  one named `vm` flat-L2 network.
- Preserve the pod's primary Kubernetes interface and add only a secondary
  interface, normally through Multus.
- Create one veth pair per attachment, placing one end on the managed bridge
  and the other in the target pod network namespace.
- Materialize and retain the rootless network namespace when an external
  endpoint exists, even when no QEMU process is running.
- Implement idempotent CNI `ADD`, `CHECK`, and `DEL` lifecycle operations.
- Reconcile stale external endpoints and namespace anchors without deleting
  live VM TAPs or unrelated pod interfaces.
- Generate host-specific Kubernetes attachment configuration without baking a
  workstation username, UID, home directory, interface, or address into the
  program or tests.
- Provide a MicroK8s PXE example with DHCP, TFTP or HTTP boot assets, and an
  optional DNS service bound only to the secondary interface.
- Preserve `vm` as a daemonless, rootless VM CLI. The CNI executable is a
  narrowly scoped privileged integration installed explicitly by an
  administrator.

## Non-goals for the first implementation

- Making the ordinary Kubernetes pod network carry Ethernet broadcasts.
- Exposing a `vm` network across multiple physical Kubernetes nodes.
- Supporting remote `vm` hosts or scheduling VMs through Kubernetes.
- Implementing Multus, DHCP, TFTP, HTTP, DNS, or a general Kubernetes operator.
- Connecting a managed bridge directly to a physical host interface or Wi-Fi
  device.
- Giving untrusted pods or ordinary Kubernetes users permission to select an
  arbitrary host user, state directory, process, or network namespace.
- Applying Kubernetes NetworkPolicy to the secondary L2 interface.
- Providing IPAM for arbitrary service pods. The first example uses an
  explicit service address and leaves workload VM addressing to DHCP.
- Replacing the dedicated PXE, DHCP, or gateway VM profiles. Pod services are
  an additional deployment choice.
- Promising a pure veth implementation before cross-user-namespace movement is
  proven on supported kernels.

## Proposed CLI

Install Multus according to the Kubernetes distribution's supported process,
then install the `vm` CNI binary explicitly:

```sh
just install-cni
vm network attachment kubernetes default \
  --name vm-default \
  --output vm-default-network.yaml
kubectl apply -f vm-default-network.yaml
kubectl apply -f pxe.yaml
vm run --name workload examples/workload
```

`vm network attachment kubernetes` generates a
`NetworkAttachmentDefinition` for the current `vm` user and selected canonical
network. The output is host-specific deployment configuration and must contain
immutable identity rather than relying on environment discovery when CNI runs:

```yaml
apiVersion: k8s.cni.cncf.io/v1
kind: NetworkAttachmentDefinition
metadata:
  name: vm-default
spec:
  config: |-
    {
      "cniVersion": "1.0.0",
      "type": "vm-bridge",
      "networkID": "<canonical-network-uuid>",
      "ownerUID": 1000,
      "stateDir": "/absolute/path/to/vm/state"
    }
```

The UID and path above illustrate generated fields; they are never constants.
The generator resolves the network by exact name, UUID, or unique UUID prefix,
checks ownership of the selected state directory, and emits the canonical UUID.
It should support YAML or JSON output without applying it automatically.

The pod requests the generated attachment through Multus:

```yaml
metadata:
  annotations:
    k8s.v1.cni.cncf.io/networks: vm-default
spec:
  nodeSelector:
    kubernetes.io/hostname: <the-vm-host-node>
```

The PXE container binds DHCP and boot services to `net1`. The example must not
depend on `eth1` enumeration or bind DHCP to `eth0`.

### Diagnostic CLI

Expose read-only diagnostics through the ordinary CLI:

```sh
vm network attachments default
vm network attachment inspect <attachment-id>
```

The first implementation should not expose a general command that lets an
unprivileged caller attach arbitrary host network namespaces. Mutating endpoint
operations belong to the CNI protocol and an internal library shared with
tests. A later expert command may expose them only if its authorization and
namespace-path contract are clear.

## Data model

This feature has three distinct state classes:

- existing canonical `domain.Network` objects remain the durable desired L2
  networks;
- root-controlled CNI configuration selects one canonical network and one
  rootless owner without becoming project state; and
- disposable external-endpoint records describe live Kubernetes attachments
  and namespace leases for recovery and diagnostics.

Do not add pod names, Kubernetes UIDs, or Multus resources to canonical
machine/network state. Kubernetes remains authoritative for its sandboxes, and
`vm` retains only the CNI attachment identity needed to check or remove its
host-side resources. The concrete CNI and runtime structures are defined in
the following sections.

## CNI contract

Install a separate `vm-bridge` binary into the host's configured CNI binary
directory. It follows the CNI stdin/environment protocol and delegates domain
logic to a small Go package rather than recursively invoking the public `vm`
CLI.

Required configuration fields:

```go
type CNIConfig struct {
    CNIVersion string `json:"cniVersion"`
    Name       string `json:"name"`
    Type       string `json:"type"`
    NetworkID  string `json:"networkID"`
    OwnerUID   int    `json:"ownerUID"`
    StateDir   string `json:"stateDir"`
    MTU        int    `json:"mtu,omitempty"`
}
```

Rules:

- `NetworkID`, `OwnerUID`, and `StateDir` are required; runtime lookup does not
  guess a login user from `$HOME`, `SUDO_USER`, the first running QEMU, or a
  directory scan.
- The canonical network UUID must still exist and the configured UID must own
  its state directory and canonical state file.
- A configured MTU, if present, must equal the canonical network MTU. It is an
  assertion, not an override.
- CNI `containerID`, `netns`, and `ifName` form the runtime attachment identity.
- `ADD` is idempotent for an identical identity and configuration. Conflicting
  reuse is an error with no partial link left behind.
- `CHECK` proves that both veth ends exist, the bridge-side link is enslaved to
  the expected bridge, the pod-side link is in the expected namespace and has
  the requested name, both ends are up, and MTUs match.
- `DEL` succeeds when the endpoint or pod namespace has already disappeared.
- CNI output reports the added interface and does not claim an address unless
  an explicit later IPAM contract provides one.
- Plugin stdout contains only CNI result JSON. Diagnostics go to stderr.

## Namespace and link implementation

The current runtime finds the shared namespace through a live QEMU PID. That
is insufficient because Kubernetes may create the PXE pod before starting any
VM. Introduce a common namespace lease abstraction used by QEMU attachments
and external endpoints:

```go
type NamespaceLease interface {
    UserNamespacePath() string
    NetworkNamespacePath() string
    Release() error
}

type ExternalEndpoint struct {
    ID          string `json:"id"`
    NetworkID   string `json:"network_id"`
    ContainerID string `json:"container_id"`
    IfName      string `json:"if_name"`
    HostLink    string `json:"host_link"`
    PeerLink    string `json:"peer_link"`
    NetNSInode  uint64 `json:"netns_inode"`
    OwnerUID    int    `json:"owner_uid"`
}
```

The namespace lease must provide these properties:

- The first QEMU or external endpoint creates the rootless user/network
  namespace and reconciles all canonical bridges.
- QEMU can continue retaining the namespace through its inherited descriptor.
- If an external endpoint exists before any QEMU, a minimal namespace-holder
  process retains the namespace. It has no listener, API, elevated host
  capability, or continuously running reconciliation loop and is not a
  general-purpose daemon.
- The holder exits when no live QEMU and no live external attachment requires
  the namespace. A reference-count value alone is not trusted after crashes;
  cleanup is derived from validated live resources.
- Namespace identity uses opened descriptors or namespace inode/device
  identity, not PID alone, to avoid PID-reuse errors.
- User and network namespace handles are passed or opened deliberately. The
  integration must not assume that entering only the network namespace grants
  the capabilities used to manage its bridge.

Preferred `ADD` sequence:

1. Validate configuration and take the existing per-user state/process lock.
2. Resolve the canonical network by UUID and acquire a namespace lease.
3. Reconcile the selected bridge and its MTU.
4. Validate the target pod network namespace without following a substituted
   path after validation; retain an open descriptor for the operation.
5. Create collision-resistant Linux-safe veth names derived from the endpoint
   identity.
6. Attach the bridge-side endpoint to the managed bridge and set it up.
7. Move the peer into the pod network namespace, rename it to the requested
   CNI interface name, set its MTU, and set it up.
8. Verify both sides and atomically record disposable runtime attachment state.
9. Return the CNI result and release the operation lock while retaining the
   namespace lease through the required runtime anchor.

Failure unwinds links, runtime records, and newly created holders in reverse
order. It never removes a pre-existing interface after an identity conflict.

### Kernel feasibility gate

The first implementation phase must prototype veth creation and movement
between:

- a network namespace owned by the unprivileged `vm` user namespace; and
- a Kubernetes pod network namespace owned and prepared by the host's CNI.

The prototype must run with the same AppArmor and user-namespace restrictions
as the supported Ubuntu host. Initial-namespace root may have the necessary
authority, but this behavior must be demonstrated rather than assumed.

If direct veth movement is not portable, retain the same CNI and lifecycle
contract while selecting the smallest audited connector that preserves full
Ethernet frames. Any fallback must document performance, MTU, broadcast,
multicast, checksum-offload, and process-lifecycle behavior. An L3 proxy,
NodePort, or DHCP-unaware tunnel is not an acceptable substitute.

## State and locking

Canonical networks remain in the existing atomically replaced, process-locked
JSON state. External endpoint records are disposable runtime state because
Kubernetes is authoritative for pod existence. Keep them in a separate
locked runtime registry so a CNI operation cannot accidentally rewrite
machine definitions as root.

The registry must:

- live below an explicitly configured runtime directory owned or dedicated to
  the selected `vm` user;
- use atomic write, fsync, rename, and process locking behavior equivalent to
  canonical state;
- never leave root-owned files in the user's canonical state directory;
- record enough identity to make `ADD`, `CHECK`, `DEL`, and crash recovery
  deterministic;
- tolerate CNI `DEL` after a reboot, missing namespace, or partial `ADD`; and
- distinguish multiple pod attachments to the same managed network.

Normal `vm` command-start reconciliation learns about live external leases so
it does not tear down their namespace. CNI invocation performs its own narrow
reconciliation because Kubernetes may call it while no `vm` command is active.
Lock ordering between canonical state, endpoint state, and namespace lifecycle
must be documented and tested for deadlocks.

## Privilege and security boundary

Kubernetes CNI execution is privileged. Installing `vm-bridge` therefore adds
a new host security boundary even though QEMU and the ordinary `vm` CLI remain
unprivileged.

Required controls:

- Installation is explicit and root-owned; `vm install` as an ordinary user
  does not silently add a CNI binary.
- The plugin accepts only an absolute allowlisted state directory and numeric
  owner UID from root-controlled CNI configuration.
- Paths are opened without unsafe symlink traversal and checked for ownership,
  type, and permissions.
- Network selection is by canonical UUID. Pod-supplied annotations cannot
  inject bridge names, commands, namespace PIDs, or state paths.
- The target namespace comes only from the CNI runtime argument and is held by
  descriptor while used.
- Interface names are derived or strictly validated to Linux limits.
- Commands are executed without a shell wherever possible.
- Logs and errors never expose secrets or unrelated process environment.
- The example explains that a pod on this secondary interface can sniff,
  spoof, and disrupt that Ethernet segment and that ordinary NetworkPolicy may
  not govern it.
- The PXE pod uses only the Linux capabilities required by its chosen DHCP/PXE
  implementation and is not privileged by default without evidence.

A threat-model review is required before calling the feature accepted.

## PXE service example

Add `examples/kubernetes-pxe/` with:

- MicroK8s/Multus prerequisites and version notes;
- a generated or templated `NetworkAttachmentDefinition`;
- a pinned PXE service image or reproducible local build;
- Kubernetes manifests for DHCP plus TFTP/HTTP boot services;
- an explicit static service address on `net1`;
- a workload image with network-first boot and an initially blank disk;
- commands to launch the workload on the same managed network; and
- probes proving DHCP discovery, lease issuance, boot-file retrieval, and
  successful kernel/initrd download.

The pod remains on the ordinary CNI through `eth0` for Kubernetes management.
The service configuration binds DHCP only to `net1`; it must not answer DHCP
on the cluster, host, Wi-Fi, VPN, or physical LAN interfaces. Only one
authoritative DHCP service may run on the selected managed segment.

The example is node-local. It generates or asks the user to supply the actual
Kubernetes node name and never commits the developer workstation's hostname,
UID, paths, DNS servers, or interface names.

## Interaction with existing and planned features

- Multi-NIC support allows a service pod to attach independently to admin,
  provisioning, and dataplane networks. The first accepted CNI attachment is
  one network per `NetworkAttachmentDefinition`, repeatable through Multus.
- YAML stack support may later reference an external Kubernetes service, but
  it must not make Kubernetes objects part of `vm stack up` in this project.
- The three-node Kubernetes VM example is separate: that plan runs Kubernetes
  inside VMs, while this plan attaches a host MicroK8s pod to their L2 segment.
- Point-to-point/DPU networks may reuse the endpoint abstraction after their
  attachment limits and ownership rules are defined.
- A future DHCP relay could reduce how many service pods need direct L2
  attachment, but the relay itself still requires an endpoint on the managed
  segment.

## Implementation phases

1. Build a throwaway host integration prototype proving veth movement, DHCP
   broadcast, MTU behavior, cleanup, and namespace retention across the two
   user-namespace ownership domains.
2. Refactor rootless network namespace creation into descriptor-safe leases
   shared by QEMU and external endpoints.
3. Add the locked disposable endpoint registry and idempotent attach, check,
   detach, and reconciliation library operations.
4. Implement the CNI protocol in a dedicated `vm-bridge` executable with unit
   tests that enforce clean stdout and CNI error results.
5. Add explicit host installation/removal recipes and generated,
   host-specific `NetworkAttachmentDefinition` output.
6. Test with Multus on single-node MicroK8s, including pod deletion,
   recreation, failed sandbox setup, and host reboot recovery.
7. Build and exercise the PXE example from DHCP discovery through boot asset
   download by a blank VM.
8. Complete the privilege threat model, update durable design/status docs, and
   remove this TODO file.

## Verification strategy

- Parser tests for required CNI fields, unknown fields, malformed UUIDs,
  invalid UIDs, relative paths, unsafe symlinks, interface names, and MTU
  assertions.
- CNI lifecycle tests proving repeated `ADD` and `DEL` are idempotent and
  conflicting reuse fails without deleting existing links.
- Namespace identity tests covering PID reuse, dead holders, live QEMU-only
  leases, endpoint-only leases, and the transition between them.
- Failure-injection tests at every `ADD` step proving reverse cleanup and no
  leaked holder process, veth, lock, or runtime record.
- Concurrent CNI/CLI tests under the race detector and subprocess tests for
  cross-process locking.
- Reconciliation tests for deleted pods, missing netns paths, manually removed
  links, crashed CNI calls, stale runtime files, and host reboot.
- Command-runner tests use synthetic namespace/link identities and contain no
  workstation-specific interface, UID, route, DNS address, or hostname.
- Rootless host integration tests verify unprivileged VM lifecycle remains
  unchanged with and without the optional CNI installation.
- Live MicroK8s test proves a pod keeps primary CNI connectivity while raw
  Ethernet broadcast and unicast work through its secondary interface.
- Packet-level PXE test proves DHCP request/response and TFTP or HTTP boot
  traffic traverse the managed bridge without entering the host LAN.
- MTU tests cover full-size frames and expected failure above the configured
  network MTU.
- Run `go test -race ./...`, `go vet ./...`, CNI conformance-relevant tests,
  `git diff --check`, and the complete example verification.

## Acceptance criteria

- A MicroK8s pod receives `net1` on a named `vm` managed L2 network while
  retaining its normal Kubernetes interface.
- A blank VM on that network receives a DHCP response from the pod and fetches
  its PXE boot artifacts from the pod.
- The pod can start before any QEMU process; its endpoint retains the rootless
  namespace and canonical bridge for as long as needed.
- Stopping every VM does not break a live service attachment. Deleting the
  final service pod and stopping the final VM releases all disposable network
  resources.
- CNI `ADD`, `CHECK`, and `DEL` survive retries and partial failures without
  corrupting canonical JSON state or leaving root-owned user state files.
- Pod recreation produces a working attachment without requiring manual link
  or namespace cleanup.
- A pod cannot select an arbitrary bridge, host user, state directory, or
  process through its workload-controlled annotations.
- The ordinary `vm` CLI and QEMU processes remain daemonless and rootless; the
  only privileged component is the explicitly installed, narrowly scoped CNI
  invocation path.
- The implementation and tests contain no machine-specific host interface,
  username, UID, path, route, DNS address, or Kubernetes node name.

## Risks

- Linux may restrict moving veth devices between network namespaces owned by
  different user namespaces on some supported kernels or security profiles.
- A privileged CNI parsing user-controlled paths or names could become a host
  escape or confused-deputy vulnerability.
- CNI calls can be concurrent, retried, or killed at any step, exposing races
  in link names, state locks, and namespace-holder lifetime.
- Kubernetes may invoke `DEL` after the pod namespace is already gone or omit
  cleanup during node failure.
- MicroK8s CNI layout and Multus installation details can change independently
  of this project.
- Secondary interfaces may bypass NetworkPolicy and let a compromised service
  spoof DHCP, ARP, IPv6 router advertisements, or PXE content.
- Incorrect service binding could expose DHCP to the primary pod network or a
  host LAN.
- MTU and offload behavior across a cross-namespace veth may differ from VM
  TAP behavior and obscure PXE or later overlay failures.
- A namespace holder could be mistaken for a daemon or leak after crashes if
  lease reconciliation is not based on live kernel state.

## Unresolved decisions

- Whether direct veth movement works reliably across all initially supported
  Ubuntu kernel, AppArmor, user-namespace, and MicroK8s combinations.
- Whether `vm-bridge` should use the CNI bridge helper libraries or a smaller
  project-owned netlink implementation.
- Where the root-owned endpoint runtime registry lives and how normal rootless
  `vm` commands obtain a safe read-only view of its leases.
- Whether namespace retention should use a minimal holder process, mounted
  namespace handles, or another descriptor owner when no QEMU exists.
- Whether installation belongs only in `just install-cni` or also gains an
  explicit `vm system install-cni` command.
- How the generated attachment selects and validates the exact Kubernetes
  node without encoding it into portable source manifests.
- Whether the first PXE pod uses dnsmasq, Kea plus a separate boot server, or
  the project's existing service-image components.
- Whether static service IP configuration belongs in Multus IPAM, pod startup,
  or the service image; it must have one clear owner.
- Whether IPv6 DHCP/PXE and router advertisements enter the first delivery or
  remain a later extension.
- Whether external endpoint support should initially accept only flat L2
  networks or define attachment policy for point-to-point networks as well.

## Known consumers

- A host MicroK8s-managed DHCP/PXE/DNS service for provisioning `vm` guests.
- Future Kubernetes-managed control services attached to admin or BMC
  networks.
- DPU and Redfish labs that may need packet capture, DHCP relay, or test
  services as peers on isolated emulated fabrics.
