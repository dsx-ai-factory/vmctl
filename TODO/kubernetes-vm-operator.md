# Kubernetes VMOperator

Status: proposed

## Motivation

Kubernetes users should be able to declare and operate individual `vm` virtual
machines and multi-VM stacks with ordinary Kubernetes resources instead of
logging into every hypervisor node and running imperative commands. A VM
operator would add Kubernetes-style desired state, stack-wide admission, node
placement, status conditions, ownership, and deletion while reusing the
existing `vm` image, QEMU, networking, probe, and reconciliation contracts.

This is not a reason to create a second VM implementation or another installed
binary. The recommended shape adds controller and node-agent modes to the same
`vm` executable. The Kubernetes API becomes the cluster-level desired-state
source; the node agent maps assigned resources into one node-local `vm` state
directory and invokes the same internal lifecycle engine as the CLI.

The first useful acceptance target is deliberately smaller than KubeVirt: one
operator installation, one Linux/KVM node, one preloaded immutable image, and
one `VirtualMachine` resource that reaches `Ready`, survives controller
restart, stops and starts declaratively, and is cleaned up safely.

## Recommended architecture

Run the same `vm` executable in two Kubernetes workloads:

- An unprivileged, leader-elected controller Deployment watches cluster API
  resources, validates references, expands stacks, creates scheduling-carrier
  Pods, records their node assignments, coordinates finalizers, and aggregates
  status.
- A node-local agent DaemonSet watches only resources assigned to its node and
  reconciles them through a dedicated node-local `vm` state directory.

```text
Kubernetes API / optional Kueue
     |
     | VMStack and VirtualMachine desired state
     v
VMOperator controller Deployment
     |
     | reservation Pods -> scheduler bindings -> durable VM assignments
     v
node A agent --------------------------------- node B agent
     |                                             |
node-local vm state                          node-local vm state
     |                                             |
QEMU + managed bridges                      QEMU + managed bridges
```

A Pod per VM is the recommended Kubernetes scheduling carrier. Its resource
requests, affinity, topology constraints, priority, and eventual `spec.nodeName`
let the operator reuse the Kubernetes scheduler. The Pod remains alive while
the VM owns the reservation; deleting or evicting it is a lifecycle event, not
permission to leave an unaccounted QEMU process running.

The first implementation may keep QEMU under the node agent while a minimal
reservation container holds scheduler capacity, but that separates scheduler
accounting from cgroup enforcement. Before calling the operator production
safe, either QEMU must run in the reservation Pod's cgroup or the node agent
must prove an equivalent enforceable mapping. A future `vm operator runner`
mode could launch QEMU inside the Pod while the node agent retains ownership of
host networking and passes already-open TAP descriptors over a node-local Unix
socket. A launcher Pod must not create an independent bridge universe.

The controller and agent communicate only through Kubernetes resources,
status, and Leases. They do not require a new bespoke RPC service. Exactly one
agent is authoritative for an assignment, and the controller does not execute
QEMU or mutate node-local SQLite directly.

## Scope

- Add one versioned Kubernetes API group with `VMStack` and `VirtualMachine`
  custom resources and status subresources.
- Add controller and node-agent modes to the existing `vm` binary.
- Install the controller, agent, CRDs, ServiceAccounts, RBAC, and required
  security configuration through generated or checked-in Kubernetes manifests.
- Expand a `VMStack` into owned `VirtualMachine` resources and one scheduling
  carrier Pod per VM.
- Place each VM on one eligible KVM-capable Linux node through the ordinary
  Kubernetes scheduler and keep that assignment stable until an explicit
  replacement policy permits movement.
- Optionally integrate stack carrier Pods with Kueue for queueing, quotas,
  priority, all-at-once Pod-group admission, and topology-aware placement.
- Map the Kubernetes object UID to one durable node-local VM identity.
- Support declarative `Running` and `Stopped` power states.
- Resolve a preloaded immutable image identity rather than following a mutable
  image tag after assignment.
- Carry the existing profile, CPU, memory, NIC, environment, readiness, and
  health intent that has a safe Kubernetes representation.
- Publish `Pending`, `Scheduled`, `Provisioning`, `Running`, `Stopped`,
  `Ready`, `Degraded`, and deletion progress through standard Conditions.
- Use `metadata.generation` and `status.observedGeneration` so callers can tell
  whether status covers the latest desired state.
- Use finalizers to stop QEMU and clean node-owned disposable artifacts before
  the API object disappears.
- Recover after controller, agent, and node reboot without allocating a new VM
  identity or silently changing its immutable image.
- Expose events and structured diagnostics without placing secrets or private
  guest data in status.
- Preserve the existing explicit privilege boundary: Kubernetes installation
  grants the node agent reviewed capabilities and device access; the controller
  remains unprivileged.
- Validate stack placement against its network semantics. Networks local to one
  `vm` namespace require co-location; a stack may span nodes only when every
  shared network has an accepted cross-node realization.

## Non-goals for the first implementation

- Reimplementing KubeVirt, libvirt, CDI, Cluster API, or the Kubernetes
  scheduler.
- A separate `vm-operator`, launcher, networking, or privileged helper binary.
- Live migration, automatic evacuation, high availability, or transparent
  restart on a different node.
- More than one writer for a node-local VM or automatic adoption of arbitrary
  pre-existing CLI-created VMs.
- Building Packer images from an untrusted Custom Resource.
- Pulling mutable image tags without a recorded immutable digest.
- A general-purpose OCI disk distribution and node cache protocol in the first
  slice; that should be an independently testable prerequisite.
- Arbitrary host paths, QEMU arguments, commands, namespace PIDs, device nodes,
  Linux capabilities, or bridge names supplied through a VM resource.
- Kubernetes `exec` masquerading as the existing `vm shell` transport contract.
- Cross-node L2 in the first single-node acceptance test. Later multi-node VM
  networks should consume the managed network-pair/WireGuard/VXLAN design rather
  than invent an operator-only overlay.
- Requiring Kueue for users who only need ordinary Kubernetes scheduling. It is
  an optional admission and topology integration, not the VM runtime API.
- Kubernetes Services, Ingress, LoadBalancer integration, a cloud-provider,
  or guest IP address management.
- Treating pod NetworkPolicy as a security boundary for guest Ethernet
  networks managed outside the pod network.
- A Cluster API infrastructure provider in the first delivery. That is a
  related but distinct API for building Kubernetes nodes, not the generic VM
  workload API described here.

## Proposed Kubernetes API

Use a project-owned API group selected before implementation. A `VMStack`
owns a set of VM templates and stack-wide admission/placement policy:

```yaml
apiVersion: infrastructure.vm.example/v1alpha1
kind: VMStack
metadata:
  name: build-lab
  namespace: labs
  labels:
    kueue.x-k8s.io/queue-name: lab-queue
spec:
  powerState: Running
  placement:
    mode: Spread
    maxNodes: 2
    topology:
      preferred: topology.kubernetes.io/zone
  networks:
    build-network:
      crossNode: required
  virtualMachines:
    control:
      image: {name: ubuntu-24.04, digest: "sha256:0123456789abcdef..."}
      resources: {cpus: 4, memoryMiB: 8192}
      networks: [{name: build-network}]
    worker:
      replicas: 3
      image: {name: ubuntu-24.04, digest: "sha256:0123456789abcdef..."}
      resources: {cpus: 8, memoryMiB: 16384}
      networks: [{name: build-network}]
```

The controller expands this into individually owned `VirtualMachine`
resources. A conceptual child resource is:

```yaml
apiVersion: infrastructure.vm.example/v1alpha1
kind: VirtualMachine
metadata:
  name: build-worker
  namespace: labs
spec:
  powerState: Running
  image:
    name: ubuntu-24.04
    digest: sha256:0123456789abcdef...
  profile: default
  resources:
    cpus: 4
    memoryMiB: 8192
  placement:
    nodeSelector:
      vm.example/kvm: "true"
  networks:
    - name: build-network
      ip: 10.80.0.20/24
  environment:
    - name: ROLE
      value: worker
    - name: BOOTSTRAP_TOKEN
      valueFrom:
        secretKeyRef:
          name: cluster-bootstrap
          key: token
  readiness:
    kind: cloud-init
  deletionPolicy: Delete
status:
  observedGeneration: 3
  nodeName: worker-a
  vmID: 0b03f4b7-0ec8-4ee3-9967-af09e71cdb66
  imageDigest: sha256:0123456789abcdef...
  phase: Running
  conditions: []
```

Names and exact nesting remain provisional. The API contract should favor
Kubernetes conventions while preserving `vm` semantics:

- `spec.image.digest` is immutable for one realization. A tag may be accepted
  as input only if the controller records the resolved digest before creation.
- `spec.powerState` is desired state, not an imperative action.
- Placement becomes sticky through status or a dedicated binding object. An
  agent must never infer ownership merely from a matching object name.
- Secret-backed environment values are read only by the assigned agent, passed
  through the existing guest-environment mechanism, and omitted from status,
  events, logs, and controller-visible rendered specs where possible.
- Fields that currently require recreation must produce a clear Condition and
  require an explicit replacement policy; v1alpha1 must not silently destroy a
  writable disk because CPU, image, network, or environment intent changed.
- `deletionPolicy: Retain` may preserve the node-local VM and disk, but retained
  ownership and later adoption require a precise, testable contract before the
  option is enabled.

Node-local managed networks probably warrant a separate `VMNetwork` resource
instead of accepting arbitrary strings forever. The smallest initial slice may
reference an operator-installed default network while the durable network API
is designed independently.

## Stack admission and node placement

The operator should not score Kubernetes nodes itself. For every
`VirtualMachine`, it creates a long-running scheduling-carrier Pod whose
resource requests mirror the VM's CPU and memory reservation and whose
affinity, tolerations, priority, topology spread, and node selectors come from
validated placement policy. The ordinary Kubernetes scheduler binds that Pod;
the operator records the resulting `spec.nodeName` as the VM's durable
assignment, and only that node's agent may realize it.

The carrier Pod stays alive for the lifetime of the running VM. It is not a
throwaway scheduling probe: deleting it would release scheduler capacity while
QEMU still consumed the node. Pod deletion, eviction, or preemption therefore
places the VM into a fencing transition. The agent must stop the owned VM, or
prove it is already stopped, before the reservation is considered released.

Kueue is an optional admission layer above those Pods:

- Each stack's carrier Pods form one Kueue Plain-Pod group using a stable group
  name and total count.
- A `LocalQueue` label places the stack into an operator-selected queue.
- Kueue admits CPU, memory, and any operator-defined VM capacity as one
  workload before the Pods are ungated.
- Kueue priority, fair sharing, cohorts, and quota borrowing decide when a
  stack may start.
- Kueue Topology-Aware Scheduling may express required, preferred, or
  unconstrained rack/zone placement without teaching VMOperator a topology
  scoring algorithm.

Kueue admission and Kubernetes Pod scheduling are distinct. Kueue normally
decides when quota is reserved and a workload may proceed; the default
scheduler binds individual Pods to nodes. Kueue Topology-Aware Scheduling can
also reserve physical topology domains, but the final VM assignment still
comes from the bound carrier Pod. See the official Kueue documentation for
[Plain Pod groups](https://kueue.sigs.k8s.io/docs/tasks/run/plain_pods/),
[Topology-Aware Scheduling](https://kueue.sigs.k8s.io/docs/tasks/run/topology_aware_scheduling/),
and the distinction between [quota admission and Pod scheduling](https://kueue.sigs.k8s.io/docs/concepts/).

Kueue preemption is safe only after VMOperator integrates it with fencing.
Kueue may delete the Pods representing a preempted Pod group. The node agent
must treat that as a request to stop the VM and must not leave QEMU running
after its quota reservation disappears. Long-lived infrastructure stacks may
use a non-preempting queue or bypass Kueue; queued/preemptible behavior is most
natural for disposable labs, CI environments, and batch VM stacks.

Placement must also respect `vm` network scope:

- `mode: CoLocated` schedules all members onto one node and works with ordinary
  node-local managed networks.
- `mode: Spread` requires every network shared by VMs on different nodes to
  declare cross-node support. With the current pair design, first acceptance is
  capped at exactly two nodes.
- The controller must not spread first and hope networking catches up. Network
  feasibility participates in admission, and VMs remain gated until the owned
  WireGuard/VXLAN realization is ready on every selected node.
- A later N-node network design is required before `maxNodes` may exceed the
  accepted cross-node topology.

Dependencies such as `gateway -> control -> workers` govern start readiness,
not resource admission. The whole stack should reserve capacity first; the
agent then starts assigned VMs in dependency order without allowing a partially
scheduled stack to deadlock while holding only some of its requested capacity.

## Proposed CLI and deployment surface

The installed Kubernetes workloads invoke modes of the same executable:

```sh
vm operator controller \
  --leader-election-namespace vm-system

vm --state-dir /var/lib/vm-operator operator agent \
  --node-name worker-a \
  --runtime-dir /run/vm-operator
```

Operator-facing setup and diagnostics should also remain in `vm`:

```sh
vm operator render > vm-operator.yaml
vm operator doctor
vm operator version
```

`render` produces pinned CRDs and installation manifests for the exact binary
version. It does not silently apply them. A later `vm operator install` would
be a separate convenience decision because it mutates an external cluster.

Users normally operate resources with `kubectl` or another Kubernetes client:

```sh
kubectl apply -f virtual-machine.yaml
kubectl wait virtualmachine/build-worker --for=condition=Ready --timeout=10m
kubectl patch virtualmachine/build-worker --type=merge \
  -p '{"spec":{"powerState":"Stopped"}}'
```

The ordinary local CLI remains authoritative only for resources outside the
operator's dedicated state directory. Direct mutation of operator-owned state
is refused unless a future explicit repair command proves Kubernetes UID and
node ownership.

## Data model and ownership

Kubernetes desired state and local runtime state have different jobs:

```text
Kubernetes VirtualMachine
  object UID
  owning stack UID
  reservation Pod UID
  generation
  desired power state
  immutable image identity
  placement and replacement policy

node-local operator_resources
  kubernetes_uid          unique ownership key
  namespace / name        display and diagnostics
  assigned_node
  assignment_epoch
  reservation_uid
  vm_id                   local vm foreign key, unique
  observed_generation
  desired_hash
  operation_state         ready | applying | deleting
  created_at / updated_at
```

The mapping receives its own Goose migration in the node agent's dedicated
state database. Object names may be reused after deletion; Kubernetes UID is
the ownership boundary. A local VM UUID remains stable through stop/start and
controller restart. The agent never accepts an assignment for another node or
changes an existing UID-to-VM mapping because status was temporarily absent.

The resource specification is normalized and hashed before mutation. The
stored hash, observed generation, and operation journal distinguish a new
desired change from a retry after interruption. SQLite remains the atomic
node-local journal; Kubernetes status is eventually consistent observation,
not a transaction coordinator.

Placement needs a single durable authority. The recommended first design uses
the bound carrier Pod's UID and `spec.nodeName`, copied into an immutable VM
assignment plus a Lease epoch. The selected agent must hold that epoch before
mutation. A replacement Pod or move to another node uses a new explicit epoch
only after the old assignment is fenced or declared unreachable under an
operator-approved recovery policy.

## Image contract

The first acceptance test uses an image already imported into the eligible
node's `vm` store and references its immutable digest. The agent verifies the
recorded size and digest using the existing versioned-image contract before
creation.

Production usefulness needs a separate image-distribution feature, likely an
OCI artifact or content-addressed HTTP import with digest verification,
node-local caching, partial-download cleanup, and garbage collection. The
operator must not make every agent run Packer or accept a host filesystem path
from an arbitrary namespace. Until distribution exists, node eligibility
reports which immutable image digests are locally available and scheduling
fails visibly when no eligible node has the requested content.

## Reconciliation and lifecycle

The controller loop:

1. Validates API references and immutable-field policy.
2. Resolves the requested image to one immutable identity.
3. Expands a stack into child VMs and gated scheduling-carrier Pods.
4. Waits for optional Kueue admission and Kubernetes scheduler bindings.
5. Copies the bound Pod UID and node into the fenced VM assignment.
6. Establishes finalizers and releases dependency-ready VMs to their agents.
7. Aggregates agent observations into Conditions without inventing runtime
   success from desired state.

The node-agent loop:

1. Watches only assignments for its exact Kubernetes node identity.
2. Acquires the assignment epoch and node-local state lock.
3. Resolves or creates the Kubernetes UID mapping.
4. Compares normalized desired intent, durable local state, and observed QEMU
   runtime.
5. Applies one idempotent lifecycle transition using the existing `vm` engine.
6. Persists completion before publishing status and events.
7. Retries transient errors with bounded exponential backoff while keeping
   invalid or destructive changes blocked behind explicit Conditions.

Deletion first marks the local operation as deleting, stops or kills QEMU
according to a documented grace policy, removes owned runtime and writable
artifacts, then removes the finalizer. A missing QEMU process is normal drift;
an identity mismatch or foreign process is a conflict and is never killed.

If the API server is unavailable, running VMs continue. The agent does not
destroy a VM merely because a watch disconnected or a cached object expired.
After reconnect, resource UID, assignment epoch, generation, and local mapping
must all agree before mutation.

## Security and privilege boundary

The controller requires only API permissions for its CRDs, status, events,
Leases, selected Secrets metadata, and Nodes needed for placement. It does not
mount KVM devices, host state, the container runtime socket, or host namespaces.

The node agent requires reviewed access to KVM, vhost-vsock, QEMU, the operator
state/runtime directories, and the networking capabilities used by `vm`.
Initial deployment may require a privileged DaemonSet, but the implementation
must document and then minimize the effective devices, host mounts,
capabilities, seccomp rules, AppArmor policy, hostPID/hostNetwork use, and
namespace access. “Privileged because it is an operator” is not an accepted
final security model.

Namespace RBAC is not enough once a resource can consume host CPU, memory,
disk, devices, and Ethernet. The first version should support operator policy
for allowed profiles, resource ceilings, images, networks, namespaces, and
node selectors. Admission rejects fields capable of escaping those policies.

Secrets must never enter annotations, status, events, command arguments, or
diagnostic bundles. Agent logs identify a Secret by namespace/name/key only.
The existing root-only guest environment artifact remains the delivery path.

## Implementation phases

1. Settle whether this is a generic VM workload operator or a Cluster API
   infrastructure provider, select the API group/kinds, and record the
   controller/agent/carrier-Pod ownership protocol.
2. Add the operator-resource state mapping, operation journal, normalized spec
   hashing, migration tests, and a fake Kubernetes-facing reconciler boundary.
3. Add `vm operator agent` using the existing lifecycle engine, a fakeable
   assignment source/status sink, node-local locking, finalization, and
   restart-safe idempotency.
4. Add `VMStack` and `VirtualMachine` v1alpha1 CRDs, stack expansion,
   scheduling-carrier Pods, scheduler-derived placement, assignment epochs,
   Conditions, Events, RBAC, and generated clients or equivalent versioned API
   machinery.
5. Add optional Kueue Plain-Pod-group admission, queue propagation,
   topology-aware annotations, preemption fencing, and a no-Kueue path using
   ordinary scheduling.
6. Add checked-in/rendered installation resources, KVM node discovery,
   reviewed agent security settings, and `vm operator doctor`.
7. Complete one-node acceptance with a preloaded immutable image, including
   create, readiness, stop/start, agent restart, controller restart, node
   reboot, invalid update, and deletion.
8. Add multi-VM stack acceptance for all-at-once admission, dependency-ordered
   startup, quota wait, and safe preemption.
9. Add exactly-two-node placement/fencing and cross-node-network acceptance
   without live migration or automatic failover.
10. Plan image distribution, `VMNetwork`, N-node networking, storage, and
   optional Cluster API integration as independent follow-on deliverables.
11. Transfer accepted API and lifecycle contracts to `docs/`, update
   `docs/implementation-status.md`, and remove this TODO in the same change.

## Verification strategy

- API tests cover defaulting, validation, conversion readiness, unknown fields,
  immutable changes, status subresources, finalizers, Secret references, and
  namespace policy.
- Reconciler tests use fake watches and clocks to cover duplicate events,
  reordered status writes, stale generations, stale assignment epochs,
  controller leader changes, API outages, and exponential backoff.
- Stack tests cover deterministic child naming, replica expansion, dependency
  cycles, whole-stack readiness, co-location, two-node spread validation, and
  refusal to spread a node-local network.
- Scheduling tests prove resource requests and placement fields are copied to
  carrier Pods, only a real Pod binding creates an assignment, and replacing a
  Pod UID cannot reuse a stale assignment epoch.
- Optional Kueue tests cover queue labels, Plain-Pod group identity/count,
  all-at-once admission, quota wait, TAS annotations, preemption, and operation
  without Kueue installed.
- State tests cover migration, Kubernetes UID uniqueness, name reuse, stable VM
  identity, desired hashing, interrupted `applying`/`deleting` operations, and
  node-local concurrent reconciliation.
- Lifecycle tests inject failure after every local mutation and prove retries
  neither duplicate VMs nor kill foreign QEMU processes.
- Security tests prove untrusted fields cannot supply host paths, bridge names,
  PIDs, QEMU arguments, commands, profiles, images, or networks outside policy.
- Redaction tests place recognizable values in Secrets and prove they never
  appear in status, events, logs, errors, argv, or rendered diagnostics.
- Controller tests run without host devices or privilege; agent tests verify
  the narrow expected device, filesystem, namespace, and capability failures.
- Environment tests use envtest or an equivalent API-server fixture for CRD,
  watch, status, finalizer, Lease, and leader-election behavior.
- Single-node live acceptance runs every VM/image/build operation through the
  `vm` tool or operator mode and proves Ready status matches an actual guest
  probe rather than QEMU process presence.
- Restart acceptance kills and recreates both controller and agent processes,
  then reboots the node while retaining state and verifies one stable object UID
  maps to one stable local VM identity.
- Two-node tests prove only the assigned agent mutates the VM and a stale agent
  cannot act after its assignment epoch is revoked.
- Accounting tests prove no running QEMU remains after its carrier Pod releases
  CPU and memory reservation, including eviction and Kueue preemption.

## Acceptance criteria

- Applying one valid `VirtualMachine` creates exactly one VM on one eligible
  Linux/KVM node through the existing `vm` lifecycle engine.
- `status.observedGeneration`, phase, node assignment, immutable image identity,
  and Conditions accurately distinguish desired, durable, and observed state.
- Declarative stop and start retain the Kubernetes UID mapping, local VM UUID,
  writable disk, NIC identity, and immutable image pin.
- Controller and agent restart do not duplicate or unexpectedly stop a VM.
- Node reboot produces visible drift and converges back to the requested power
  state without changing identity.
- Deletion removes only resources proven to belong to the object UID; foreign
  processes, disks, networks, and CLI state are untouched.
- No Secret value appears in Kubernetes-visible or process-visible diagnostic
  surfaces.
- The controller runs unprivileged, and the node agent's exceptional host
  access is explicit, documented, tested, and narrower than unrestricted host
  mutation wherever the supported kernel permits.
- The delivery installs and operates one `vm` executable, not a family of
  helper or launcher binaries.
- Applying one valid `VMStack` admits all of its carrier Pods as one unit,
  derives every node assignment from scheduler bindings, and starts members in
  dependency order without implementing a second node-scoring algorithm.
- A co-located stack never spreads accidentally; a two-node stack is admitted
  only when its shared networks have accepted cross-node realization.
- Kueue is optional. When enabled, queued stacks consume no VM runtime before
  admission, and preemption cannot leave QEMU running without a reservation.

## Risks

- A node agent capable of launching QEMU and configuring host networking has a
  large blast radius; a CRD or RBAC mistake can become host compromise.
- Kubernetes eventual consistency plus local SQLite creates two state systems;
  unclear authority or stale assignment can produce duplicate VMs.
- Kubernetes scheduling assumptions do not naturally account for VM memory,
  disk, KVM device capacity, or already-running host workloads.
- A pause-style carrier Pod can reserve scheduler capacity without containing
  the actual QEMU cgroup. If enforcement is not connected, accounting,
  eviction, OOM behavior, and namespace quotas can lie about real usage.
- Kueue preemption deletes or gates Kubernetes workload Pods; treating carrier
  Pods as disposable without first fencing their VMs would create unaccounted
  host workloads.
- Gang admission can still deadlock after quota admission if image locality,
  cross-node network readiness, or actual node fit was not represented in the
  admitted workload.
- Finalizers can strand API objects when a node is permanently unavailable;
  force-removal and retained-disk policy need explicit disaster semantics.
- HostPath state couples an object to a node and complicates replacement,
  backup, upgrades, and cluster deletion.
- Image distribution can dominate startup time and disk usage and must not
  smuggle mutable or unverified bytes beneath a digest-bearing API.
- Shared L2 networking, cross-node networks, storage attachment, and migration
  each add independent distributed-systems and privilege risks.
- Pulling Kubernetes libraries into the primary executable can substantially
  increase binary size, dependency surface, and release cadence coupling.

## Unresolved decisions

- Is the intended product a generic `VirtualMachine` workload API, a Cluster
  API infrastructure provider for Kubernetes nodes, or eventually both as
  separate controllers?
- What stable API group, resource short name, and operator namespace should be
  used?
- Should the scheduling carrier remain a minimal reservation Pod, or should a
  `vm operator runner` mode host QEMU inside that Pod so cgroup enforcement and
  scheduler accounting describe the same process?
- If QEMU runs in a runner Pod, what narrow node-local protocol passes TAP and
  disk file descriptors from the privileged agent without transferring network
  ownership or adding another binary?
- Is Kueue an optional integration or a required dependency for `VMStack`?
- Which stack classes may be preempted, and what grace/fencing contract must
  complete before Kueue reservation is released?
- Should VM CPU and memory map one-to-one to Pod requests, or include explicit
  QEMU/agent overhead and separate limits?
- Should KVM eligibility be a node label, a synthetic extended resource, or a
  Dynamic Resource Allocation claim?
- Which topology intentions belong in the stable `VMStack` API rather than
  leaking version-specific Kueue annotations directly to users?
- Is a controller plus DaemonSet agent acceptable, or is avoiding a privileged
  long-running node process a hard requirement?
- Can one node agent safely share the host's existing CLI state, or must
  operator state remain permanently isolated under `/var/lib/vm-operator`?
- What exact assignment and fencing primitive prevents two agents from acting
  during node rename, partition, controller failover, or forced recovery?
- Which spec changes are in-place, restart-required, recreate-required, or
  permanently immutable in v1alpha1?
- Is `deletionPolicy: Retain` necessary in v1, and how is retained state later
  adopted without weakening UID ownership?
- What is the first acceptable immutable image import/distribution contract?
- Should `VMNetwork` and persistent disk resources land before the operator, or
  may the first acceptance use one precreated network and ephemeral writable
  overlay?
- How should requested VM CPU, memory, disk, and KVM capacity participate in
  Kubernetes scheduling and namespace quotas?
- Can the node agent run without `hostPID` and full privilege on every supported
  host, and what exact AppArmor/seccomp/capability profile is required?
- Should Kubernetes dependencies live directly in the primary Go module, an
  internal submodule built into the same executable, or behind a small generic
  watch/client boundary to control dependency weight?
