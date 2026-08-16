# DPU-emulated systems

Status: in progress; the local Level-1 host-to-OVS-DPU-to-fabric forwarding
milestone is live-accepted. The pinned NICo integration currently uses its
FNN/HBN VPC model through an explicitly behavioral adapter. Replacing the
tower-driven adapter with the real upstream DPU agent and a behavioral NVUE/OVS
backend is planned; real HBN remains a BlueField-backed hardware tier.
Cross-host VPC acceptance, BMC bindings, and composed-system lifecycle also
remain.

## Motivation

The long-term lab should model systems where networking and infrastructure
services run on a DPU rather than directly on the compute host. A useful
virtual node is therefore a composed system, not one VM:

```text
host BMC ──manages──> host VM
                         │
                    private L2 link
                         │
DPU BMC ───manages──> DPU VM ──> external dataplane/fabric
```

Both the host and DPU need independent out-of-band management identities and
Redfish endpoints. The DPU also needs host-facing links that are private to one
host/DPU pair, plus one or more fabric, storage, admin, or service networks.

This enables Kubernetes node labs, DPU operating-system development, network
offload experiments, provisioning flows, independent failure injection, and
Redfish automation without requiring physical SmartNIC hardware.

## Scope

- Model a composed virtual system containing a host VM, DPU VM, host BMC, and
  DPU BMC.
- Give the host and DPU independent lifecycle and failure state.
- Give each compute component its own Redfish-capable BMC relationship.
- Add private L2 links between a host and its DPU using ordinary managed
  networks with explicit stack membership.
- Allow later behavioral systems to give one DPU several independent
  host-facing links so NICo-managed workload or VPC attachments can be
  represented without joining tenant networks in the physical host.
- Attach the DPU to additional managed fabric/dataplane networks.
- Run a real Open vSwitch instance inside the behavioral DPU guest used by the
  NICo lab; host-side bridges provide attachment only and do not substitute
  for the DPU dataplane.
- Prove a NICo-created VPC programs the selected supported VPC/OVN path and
  produces working tenant connectivity through the DPU guests.
- Run the pinned upstream `forge-dpu-agent` in the QEMU DPU guests so NICo Core,
  rather than the tower, supplies and acknowledges managed-host network intent.
- Attach BMC client APIs to an explicit admin/management network.
- Define fidelity levels so a networking-functional DPU is not confused with
  vendor-accurate PCIe hardware emulation.
- Provide an eventual multi-node example where every compute node owns one DPU
  and two BMCs.

## Non-goals for the first implementation

- Emulating NVIDIA BlueField, AMD Pensando, Intel IPU, or another vendor device
  register-for-register.
- Claiming production-equivalent timing, DMA, IOMMU, SR-IOV, secure boot, or
  firmware behavior.
- Implementing physical Redfish/IPMI gateways.
- Sharing one DPU among several hosts.
- Sharing one BMC between host and DPU.
- Automatically exposing management endpoints to the host LAN.
- Requiring PCIe fidelity before behavioral packet processing is useful.

## Fidelity levels

### Level 1: topology and behavioral DPU

The host sees ordinary virtual NICs. The DPU is a multi-NIC VM that forwards,
filters, routes, tunnels, or terminates services between host-facing and fabric
networks. Linux networking, OVS, eBPF, DPDK, or a custom dataplane may run in
the DPU guest.

This level is sufficient for:

- isolated host-to-DPU ownership;
- admin-plane and dataplane separation;
- DPU boot/provisioning tests;
- NAT, firewall, overlay, load-balancer, and storage-service experiments;
- independent host and DPU power/reset failures; and
- Kubernetes clusters whose node traffic traverses the DPU.

This should be the first deliverable.

### Level 2: device-backend DPU

The host sees a conventional emulated PCI device such as virtio-net, while a
DPU-side process owns or participates in its backend datapath. Candidate
transports include inherited sockets, shared memory, and vhost-user-style
backends. This level must preserve the rootless and daemonless design and must
not expose arbitrary host sockets.

This level is exploratory. A DPU VM cannot be assumed to act as a QEMU device
backend merely because it has a network connection; memory sharing, queue
ownership, lifecycle, and reconnect semantics require an explicit design.

### Level 3: SmartNIC PF/VF and PCIe fidelity

The host observes realistic physical functions, virtual functions, BARs,
mailboxes, interrupts, DMA/IOMMU behavior, and possibly representors. This may
require new QEMU devices or vendor-specific emulators and is a separate
research project.

Level 3 is not an acceptance requirement for the initial DPU feature.

## Private host-link network model

A host-facing DPU link is an ordinary managed L2 network. The initial stack
declares exactly two attachments—the host endpoint and one DPU port—and the
acceptance test checks that topology. The existing rootless Linux bridge and
TAP machinery already provides the required unicast, broadcast, multicast,
MTU, and reconnect behavior; a special point-to-point network type would not
change the dataplane.

The segment supplies no DHCP, addressing, routing, NAT, or DNS implicitly. A
generic attachment limit remains a possible later feature if dynamic
composition needs a state-level invariant, but it is not a DPU prerequisite.
A later direct socket or queue transport is only an optimization if it
preserves Ethernet semantics needed by PXE, IPv6 neighbor discovery, LLDP,
and similar protocols.

## Multiple host-facing links and VPC presentation

The one-link milestone must not imply that a DPU permanently has only one host
attachment. A later NICo consumer may require several host-facing interfaces,
with the DPU terminating VXLAN or another selected overlay on its fabric side
and mapping NICo-managed instance or VPC attachments onto distinct host-facing
ports, VLANs, or representor-like objects.

Level 1 models those paths as multiple ordered virtio NICs and separate
ordinary `vm` L2 networks. This is behavioral topology, not PCIe PF/VF or
representor fidelity. The exact mapping must follow the NICo-supported DPU/VPC
agent selected for acceptance; `vm` must not assume one NIC per VPC or create
the tenant overlay itself. Stable MAC identity, NIC role metadata, guest-side
port naming, and observable OVS ownership are required before expanding beyond
the initial host-facing link.

## Proposed CLI

This sketch assumes multi-NIC and BMC binding support already exist:

```sh
vm network create admin
vm network create fabric
vm network create node1-dpu

vm run --name node1-host-bmc \
  --profile bmc --network admin lab/bmc

vm run --name node1-dpu-bmc \
  --profile bmc --network admin lab/bmc

vm run --name node1-dpu \
  --bmc node1-dpu-bmc \
  --network node1-dpu \
  --network fabric \
  lab/dpu

vm run --name node1 \
  --bmc node1-host-bmc \
  --network node1-dpu \
  lab/host
```

This explicit form should work without a higher-level composition language.
After its behavior is understood, a declarative system or bundle file may
describe repeated nodes without turning the basic CLI into a special-purpose
DPU command.

Possible future inspection:

```sh
vm system show node1
vm system topology node1
```

The CLI must not infer that every two-NIC machine is a DPU or that every
two-attachment network is host-facing.

## Data model

Represent composed topology independently from ordinary machine records:

```go
type SystemComponent struct {
    Role      string `json:"role"`       // host, dpu, host-bmc, dpu-bmc
    MachineID string `json:"machine_id"`
}

type VirtualSystem struct {
    ID         string            `json:"id"`
    Name       string            `json:"name"`
    Components []SystemComponent `json:"components"`
}
```

The BMC bindings remain canonical relationships from the BMC plan. The system
object groups components for validation and lifecycle policy; it does not
duplicate machine, network, or binding state.

Avoid embedding the words `host` and `dpu` into the generic network model.
Those are component roles; the private link remains an ordinary reusable
network.

## BMC and Redfish model

Every composed node initially has two independent BMC machines:

- host BMC manages only the host VM;
- DPU BMC manages only the DPU VM;
- both expose distinct Redfish identities and credentials on the admin plane;
- each reports its own managed `ComputerSystem`, power state, inventory, and
  reset capabilities;
- neither BMC can control the other component unless an explicit additional
  binding is created; and
- QMP remains private and is never exposed through the admin network.

The DPU BMC should identify the DPU as a managed computer system rather than
pretending it is merely a NIC sensor owned by the host BMC. A later aggregated
chassis view may link host, DPU, and BMC resources, but it must preserve the two
independent management authorities.

Required failure tests include:

- host off while DPU and both BMCs remain on;
- DPU off while host remains on but loses its fabric path;
- host BMC unavailable without affecting DPU BMC control;
- DPU BMC unavailable without affecting host BMC control; and
- both BMCs reporting state consistent with canonical `vm` lifecycle state.

## DPU guest responsibilities

The first DPU image should be deliberately small and transparent. It should:

- assign stable names to host-facing and fabric NICs by MAC or metadata;
- enable forwarding only when explicitly configured;
- provide observable link and forwarding state;
- support an uncomplicated reference dataplane such as Linux bridge/routing;
- expose health information consumed by the DPU BMC; and
- avoid embedding workstation-specific interfaces, routes, or addresses.

OVS, eBPF, DPDK, vendor SDKs, and Kubernetes offload agents should be separate
profiles or examples layered on the basic topology.

The NICo consumer is more specific: its behavioral DPU image must run real OVS
with persistent integration-bridge identity and observable ports, tunnels, and
flows. NICo or its selected supported DPF/VPC agents own VPC intent and OVS
programming. Host-side `vm` networking must not pre-create the tenant overlay
that the test claims NICo created.

## NICo VPC dataplane proof

The pinned NICo revision's production dataplane is FNN on HBN. Its checked-in
DPF simulator advances provisioning CR status only: it does not boot a DPU,
run HBN, consume `GetManagedHostNetworkConfig`, or program OVS. The first VM
acceptance must therefore be labeled a **behavioral FNN adapter**, not a DPF,
HBN, or BlueField simulation.

The adapter runs inside each DPU guest and accepts an authenticated, versioned
desired-state document derived by the tower from a real NICo VPC and prefix.
It owns the guest-side OVS bridge, host attachment, VXLAN port keyed by NICo's
allocated VNI, and reconciliation after restart. The tower is orchestration,
not the dataplane: it creates and deletes resources through NICo REST, reads
their realized identity, and submits that identity to the adapters. First boot
must leave tenant ports disconnected until the NICo resources exist.

The initial proof uses two DPU/workload pairs on one `vm` host and one ordinary
underlay. It proves the ownership and lifecycle contract without claiming the
later cross-physical-host milestone. Replacing the adapter with the upstream
DPU agent plus a supported HBN/NVUE runtime remains the production-fidelity
upgrade path.

### Real DPU-agent fidelity tier

The next QEMU fidelity tier replaces the tower-to-adapter desired-state API
with the pinned upstream `forge-dpu-agent`. This is possible without claiming
BlueField emulation because the upstream development path supports an amd64
agent, `--override-machine-id`, `machine.is-fake-dpu`, disabled DPU-container
management, and fake implementations of hardware-facing inspection commands.
Those development controls are test-only inputs and must remain visibly
separate from production deployment guidance.

This tier requires more than installing the agent binary. NICo must discover
and pair a host and DPU, create a managed-host snapshot, and allocate an
instance whose interface belongs to the VPC. Only then does Core produce the
`ManagedHostNetworkConfig` polled by the agent. The lab should reuse upstream
machine-a-tron discovery contracts or their fixtures rather than synthesizing
database state or having the tower continue to extract and submit the VNI.

The agent should run in each DPU VM with stable NICo machine identity, Core
address, and lab-scoped TLS material. It must poll Core, consume the complete
FNN configuration, report its applied host and instance configuration versions,
publish health, and return to the admin network after instance deletion. The
tower may create REST resources and observe lifecycle state, but it must not
send DPU dataplane state directly.

Real HBN is not part of this QEMU tier. HBN's supported deployment requires a
BlueField in DPU or zero-trust mode, Service Function Chaining preparation, and
hardware representors such as `p0` and `pf0hpf`. A generic virtio QEMU guest
cannot provide those contracts faithfully. Instead, a narrowly scoped
NVUE-compatible behavioral service should accept the real agent's rendered
configuration and materialize the applicable VRF, VNI, attachment, ACL, and
tunnel behavior in guest OVS. The service is an HBN boundary simulator, not an
HBN implementation. Running the real agent with real HBN remains a separate
physical-BlueField acceptance tier.

The intermediate tier is successful only when NICo's managed-host and instance
state drives the agent without tower-side VNI submission, and NICo observes the
agent's configuration acknowledgment before declaring the instance ready. It
does not become production-fidelity merely because the upstream agent binary is
present.

The first concrete OVS acceptance uses two composed systems on two physical
hosts when available:

```text
workload A -- private host-link -- DPU A / OVS
                                      |
                         vm-managed cross-node underlay
                                      |
workload B -- private host-link -- DPU B / OVS
```

Only the DPU underlay and management planes use `vm` cross-node networks. The
tenant VPC is created through NICo. The DPU guests must then create the
corresponding OVS/OVN ports, flows, tunnel state, and VPC isolation needed for
the two workloads to communicate. A host-created cross-node tenant bridge is a
test failure because it bypasses the dataplane under test.

Acceptance records the NICo VPC, prefix, VNI, allocation, and instance
attachments; OVS bridge, port, flow, and tunnel state from both DPU guests; and
guest traffic proving that the dataplane works. Before VPC attachment, and
between different VPCs, the same traffic must fail. Restarting one DPU or its
OVS services must either reconcile the same state or surface an actionable
NICo failure.

## Dependencies

Ordered host-facing, fabric, and admin NICs are implemented as documented in
`docs/design.md`. The remaining dependencies are:

1. `TODO/bmc-stack-bindings.md` for durable BMC bindings and Redfish-capable power
   control.
2. Generic guest network configuration or a clearly documented build-time
   configuration strategy.
3. `TODO/nico-e2e-lab.md` defines the first concrete three-system consumer and
   the progressive distinction between NICo control-plane, discovery,
   behavioral DPU, and hardware-incomplete acceptance tiers.
4. `docs/cross-node-networks.md` provides the accepted two-host underlay. The
   remaining multi-member fabric work in `TODO/cross-node-l2-networks.md` is
   required before distributing larger NICo simulations across many hosts.

The multi-NIC and BMC designs should not become DPU-specific. DPU composition
is a consumer of those generic capabilities.

## Implementation phases

1. Prove a host endpoint reaches a separate fabric endpoint only through a DPU
   VM attached to both ordinary managed networks. Completed by
   `examples/behavioral-dpu` with failure and recovery acceptance.
2. Add an authenticated behavioral FNN adapter mode to the DPU profile. It
   leaves tenant ports fail-closed until it receives a versioned desired state
   and exposes deterministic bridge, tunnel, flow, and health inspection.
3. In the NICo lab, create a real VPC and prefix through REST, extract NICo's
   allocated VNI, and drive two local DPU/workload pairs from the tower.
4. Add real managed-host discovery and pairing, allocate an instance attached
   to the VPC, and run the pinned `forge-dpu-agent` in each DPU VM using its
   documented development identity controls.
5. Replace the agent's unavailable BlueField HBN dependency with an explicitly
   behavioral NVUE/OVS backend. Remove tower-side DPU desired-state submission
   and require Core polling plus agent configuration acknowledgment.
6. Expand the behavioral DPU to multiple host-facing links using stable MACs,
   guest-side port roles, and explicit stack membership.
7. On two physical hosts, use only the `vm`-managed cross-node underlay while
   NICo creates a VPC spanning workloads behind the two DPU VMs.
8. Launch independent host and DPU BMCs using the BMC plan.
9. Add a composed-system model and topology validation.
10. Exercise independent power and failure scenarios through both Redfish
   endpoints.
11. Build a two-node Kubernetes-oriented example whose node traffic traverses
   each node's DPU.
12. Run the same agent against supported HBN on physical BlueField hardware as
    a separate production-fidelity acceptance tier.
13. Investigate Level 2 device-backend fidelity as a separate proof of concept.
14. Promote accepted contracts into `docs/` and remove this TODO file when the
   feature is complete.

## Verification strategy

- Stack-contract tests proving each private host link has exactly the declared
  host and DPU endpoints and no egress bypass.
- State tests for composed component roles, UUID references, cloning, and
  deletion constraints.
- Network tests using anonymous descriptors rather than real host interface
  names.
- L2 tests for unicast, broadcast, multicast, MTU, link loss, and reconnect.
- Dataplane tests proving host traffic reaches the fabric only through its DPU.
- Guest-side OVS inspection proving both DPU VMs run the expected integration
  bridge, NICo-selected VPC tunnel, attachment ports, and programmed flows.
- Agent tests proving `forge-dpu-agent` polls Core for the expected managed-host
  configuration, reports the applied host and instance versions, publishes
  health, and reconciles after restart without tower-side desired-state input.
- Lifecycle tests proving NICo does not mark the allocated instance ready until
  the real agent acknowledges its configuration, and returns it to the admin
  network after release.
- A two-physical-host VPC test proving same-VPC DHCP or addressed unicast,
  broadcast/ARP, and bidirectional traffic traverse the DPU-created overlay.
- Negative tests proving no tenant connectivity exists before NICo creates the
  VPC, across distinct VPCs, or when the DPU OVS tunnel is removed.
- Negative tests proving one host cannot attach to another host's private DPU
  link.
- Independent Redfish power and status tests for host and DPU BMCs.
- Failure injection for each of the four component VMs.
- Reconciliation tests after unclean host, DPU, or BMC exits.
- Kubernetes smoke test with at least two DPU-backed nodes after the basic
  behavioral topology is accepted.

## Acceptance criteria

- A composed system contains one host, one DPU, one host BMC, and one DPU BMC.
- Host and DPU share a private ordinary L2 link with exactly two declared stack
  attachments.
- The DPU independently attaches to a fabric/dataplane network.
- Host-to-fabric traffic demonstrably traverses the DPU guest.
- The NICo acceptance DPU image runs real OVS, and its OVS state changes in
  response to NICo VPC lifecycle rather than host-side tenant-network setup.
- The real-agent tier runs the pinned upstream `forge-dpu-agent`; Core supplies
  its managed-host network configuration and consumes its status reports, while
  the tower never submits VNI or tunnel configuration directly to a DPU.
- The behavioral NVUE/OVS backend and physical-BlueField HBN tier are named and
  accepted separately, with no claim that generic QEMU provides HBN or
  representor fidelity.
- Two workloads on different physical hosts communicate after attachment to
  the same NICo-created VPC, while different VPCs remain isolated.
- Host and DPU have distinct Redfish endpoints, credentials, inventory, power
  state, and reset control.
- Either compute component can be powered off or reset without incorrectly
  changing the other's canonical lifecycle state.
- BMC management traffic is isolated from the dataplane.
- QMP remains private and no implementation selects a host network interface.
- The documentation states the achieved fidelity level without implying
  vendor-accurate PCIe/DMA/SR-IOV emulation.
- NICo can distinguish and pair three stable host, host-BMC, DPU, and DPU-BMC
  identity sets using its supported discovery contracts.

## Risks

- A behavioral DPU may be mistaken for hardware-faithful SmartNIC emulation.
- Four VMs per node significantly increase memory, CPU, image-build, and
  lifecycle overhead.
- OVS or OVN inside the DPU guest over a `vm` VXLAN-over-WireGuard underlay
  creates nested encapsulation; MTU and throughput are functional-lab
  properties, not hardware-performance claims.
- Boot and power dependencies can create cycles between BMCs and managed
  components.
- A DPU failure can intentionally isolate host networking, including its admin
  path, unless management topology is designed carefully.
- A trusted caller can attach another VM to a private link because the initial
  two-endpoint rule is a checked stack contract rather than a state invariant.
- Level 2 backend work may require shared memory or long-lived helpers that
  challenge the current daemonless boundary.
- Redfish identity and credential management doubles per composed node.
- The upstream agent can run on amd64 in development mode while still depending
  on HBN/NVUE semantics, hardware command output, certificates, and managed-host
  lifecycle state that a superficial process-start test would fail to exercise.
- A behavioral NVUE endpoint may accidentally validate only the configuration
  subset used by one fixture; acceptance must reject unknown required fields
  and correlate acknowledged versions with observable OVS state.

## Unresolved decisions

- Whether the host has a separate admin NIC that bypasses the DPU or all host
  network access traverses it.
- Whether the selected NICo VPC path presents each workload through a distinct
  host-facing NIC, VLAN/subinterface, representor-like port, or another
  supported attachment, and how that maps onto Level-1 virtio links.
- Whether host and DPU BMCs share one admin L2 network or use isolated
  management segments.
- Whether a declarative system/bundle file is needed before the first example.
- Whether the behavioral HBN boundary should implement the NVUE REST surface
  used by the containerized agent or consume startup configuration emitted by
  the agent's development `container-exec` mode.
- Whether machine-a-tron itself supplies the first managed-host identities or
  the separate host, DPU, and BMC VMs reuse only its supported discovery
  fixtures and contracts.
- How lab-scoped agent TLS identity is issued and delivered without copying
  cluster administrator credentials or weakening the production Core endpoint.
- Whether later dynamic composition needs a generic network attachment limit
  beyond the accepted explicit stack topology.
- How Redfish chassis/resource relationships represent host, DPU, and their
  two BMCs without inventing vendor-specific semantics.
- What concrete behavior qualifies Level 2 device-backend emulation.
- Whether Kubernetes acceptance requires DPU-mediated admin traffic,
  dataplane traffic, or both.
- Whether NICo's DPF path has a supported simulator that can run in a generic
  VM or the first lab must stop honestly at a behavioral DPU-agent boundary.
