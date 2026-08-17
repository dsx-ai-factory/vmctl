# NICo end-to-end virtual lab

Status: in progress; real DPU-agent/NVUE boundary and the distinct-BMC NICo
DHCP/PXE/Site Explorer association tier are live-accepted; PXE/scout host
provisioning is required before restoring the VPC instance tier

## Motivation

The repository needs a reproducible virtual lab that deploys NVIDIA Infra
Controller (NICo) from the `NVIDIA/infra-controller` repository and exercises
its host and DPU lifecycle workflows without physical racks. The target lab
contains three composed systems. Each system has four independently observable
and controllable VMs:

```text
system-1: host-1 + host-bmc-1 + dpu-1 + dpu-bmc-1
system-2: host-2 + host-bmc-2 + dpu-2 + dpu-bmc-2
system-3: host-3 + host-bmc-3 + dpu-3 + dpu-bmc-3

site controllers: site-controller-1 + site-controller-2 + site-controller-3
deployment control: nico-tower
```

The managed systems account for 12 VMs, not nine: each DPU has its own BMC in
addition to the host BMC. NICo runs on three separate Kubernetes
site-controller VMs. Managed hosts and site-controller nodes must never
overlap, making the core lab 15 VMs before any dedicated gateway, registry, or
other service appliance is added.

The lab must use distinct guests and NICo's production DHCP, PXE, scout,
`DiscoverMachine`, and DPU-agent interfaces to validate real network, boot,
power, and failure boundaries. An in-cluster machine simulator is not part of
the accepted topology.

## Scope

- Add `examples/nico-e2e/` as the eventual runnable example.
- Boot a three-node Kubernetes cluster on `site-controller-1` through
  `site-controller-3`.
- Deploy NICo prerequisites and NICo services from an explicitly pinned
  `NVIDIA/infra-controller` revision.
- Run source acquisition, Helm tooling, cluster-readiness polling, deployment,
  and deployment verification from a dedicated tower VM rather than host-side
  `vm shell` orchestration.
- Run every NICo setup, lifecycle demonstration, and application-level
  verification from the tower. Host automation is limited to image and stack
  lifecycle through `vm` plus observation of published results.
- Require tower demonstrations to use production-feasible NICo, Kubernetes,
  Redfish, DPU-agent, and service interfaces. Do not write controller databases,
  force internal state transitions, or program a dataplane from state extracted
  above the production component that owns it.
- Place any hardware simulator behind the same documented interface and
  lifecycle boundary as the unavailable production component, and label that
  boundary in setup output and acceptance results.
- Model one host, one host BMC, one DPU, and one DPU BMC per composed system.
- Give host and DPU BMCs distinct Redfish identities, credentials, inventory,
  firmware state, health state, and lifecycle authority.
- Provide separate OOB, Kubernetes/site-controller, DPU-control/provisioning,
  fabric, and per-system host-facing networks.
- Reuse NICo's BMC mock fixtures and expected-machine formats when implementing
  the distinct host-BMC and DPU-BMC guests, without deploying machine-a-tron.
- Exercise discovery, expected-machine matching, BMC exploration, host/DPU
  pairing, power control, PXE or HTTP boot, and failure recovery in progressive
  acceptance tiers.
- Run real OVS inside every behavioral DPU VM and prove NICo VPC creation,
  prefix/allocation, attachment, isolation, and deletion against that guest
  dataplane.
- Use `vm` cross-node networking only for the DPU underlay and management
  planes; NICo and its supported DPU agents must create the tenant overlay.
- Produce deterministic setup, verification, diagnostics, and teardown scripts.
- Keep the example rootless and daemonless from `vm`'s perspective.

## Non-goals

- Register-accurate BlueField PCIe, DMA, IOMMU, SR-IOV, representor, or firmware
  emulation.
- Claiming that a generic aarch64 VM is hardware-equivalent to BlueField.
- Running production credentials, production PKI, or an externally reachable
  NICo deployment.
- Testing thousands of simulated machines.
- Making every NICo service mandatory in the first bootable milestone.
- Hiding unsupported behavior behind a passing smoke test. Each acceptance tier
  must state what is simulated and what is exercised across real VM boundaries.

## Proposed CLI and example workflow

The stable user workflow should remain ordinary stack and shell operations:

```sh
just build
export NICO_E2E_TOWER_TOKEN="$(openssl rand -hex 32)"
export NICO_E2E_DPU_TOKEN="$(openssl rand -hex 32)"
build/bin/vm --state-dir .state stack validate -f examples/nico-e2e/vm.yaml
./examples/nico-e2e/run-control-plane.sh
./examples/nico-e2e/deploy-nico.sh
./examples/nico-e2e/verify-nico.sh
build/bin/vm --state-dir .state stack down --force -f examples/nico-e2e/vm.yaml
```

The example may add a higher-level repeated-system declaration only after the
ordinary explicit YAML is proven. A possible future form is:

```yaml
systems:
  system-1:
    host: host-1
    host_bmc: host-bmc-1
    dpu: dpu-1
    dpu_bmc: dpu-bmc-1
```

The first tower milestone may use disposable test credentials supplied through
`valueFrom.env`; resolved values follow the documented plaintext VM environment
contract. Production credentials eventually require protected secret objects
and `valueFrom.secret`. Helm, Helmfile, kubectl, and the pinned NICo source live
inside the tower image and are deployment dependencies, not host requirements
or additions to the minimal K3s controller image.

## Proposed topology and data model

The initial network plan is:

```text
oob                host BMCs, DPU BMCs, NICo DHCP/DNS/PXE/health clients
site-controller    three Kubernetes hosts and NICo service VIPs
dpu-control        DPU management/provisioning endpoints and DPU cluster VIP
fabric             DPU underlay/dataplane interfaces
system-N-host      private host-N <-> DPU-N ordinary L2 network
```

For a distributed acceptance run, `fabric` is the `vm`-managed cross-node
underlay. Each `system-N-host` link remains local to its host/DPU pair. A NICo
VPC must materialize inside the DPU guests as real OVS/OVN state and carry
traffic between those private host links. The stack must not declare a
cross-node tenant network, because doing so would bypass NICo and make a false
positive possible.

The generic `vm` model should gain ordered NIC attachments and durable BMC and
system relationships rather than NICo-specific fields:

```go
type MachineNIC struct {
    NetworkID   string
    NetworkName string
    Role        string
    MAC         string
    IP          string
}

type BMCBinding struct {
    ID            string
    BMCID         string
    TargetID      string
    Transport     string
    CredentialRef string
}

type VirtualSystem struct {
    ID         string
    Name       string
    Components map[string]string // host, host-bmc, dpu, dpu-bmc -> machine UUID
}
```

Host and DPU identities used for NICo discovery must be stable across restarts:
machine UUID, serial number, BMC MAC, DPU MAC, Redfish system UUID, and any LLDP
chassis/port identifiers must not be regenerated by guest boot scripts.

## Required `vm` features

1. Ordered multi-NIC support in CLI, SQLite state, stack YAML, QEMU launch,
   reconciliation, cloning, and destruction.
2. Private ordinary L2 networks with exactly the host and DPU attachments
   declared and checked by each stack.
3. Durable host-BMC and DPU-BMC bindings with least-privilege power/reset
   mediation and no guest access to raw QMP.
4. A composed-system relationship joining the four VMs without merging their
   independent lifecycle state.
5. Stable guest-visible NIC ordering, MAC identity, and role metadata.
6. Optional software TPM attachment and persistent TPM state if the selected
   NICo discovery/attestation tier requires it.
7. Stack inputs and redacted secret references for registry, BMC, Vault,
   Keycloak, and NICo bootstrap credentials.
8. Persistent data volumes for Kubernetes/NICo state when destructive and
   restart recovery tests require VM replacement rather than simple reboot.
9. Stack diagnostics that expose which component, network, probe, or binding
   blocked a large topology.
10. Explicit CPU, memory, and disk capacity planning so the 15-VM lab fails
    before mutation when the workstation cannot host the requested footprint.
11. Structured stack environment inputs so the tower can receive an explicit
    runtime-supplied lab credential without a host-side deployment shell.
12. Cross-node network membership sufficient to place DPU/workload pairs on at
    least two physical hosts while preserving one reachable DPU underlay.
13. A DPU image with real OVS, deterministic interface roles, durable bridge
    identity, and guest-side diagnostics for ports, tunnels, flows, and service
    health.

## NICo deployment requirements

### Selected first VPC contract

Revision `0838a985c3c4bcd2c38471ff85812f36882968ce` implements tenant VPCs
through FNN/HBN. Its `dev/k8s/dpf-sim-controller` is intentionally limited to
DPF provisioning status and supplies no dataplane. The lab will not describe
that simulator as an OVN, HBN, or DPU-agent replacement.

The current VPC tier enables NICo REST and its pinned development Keycloak and
runs the exact `forge-dpu-agent` binary from the pinned Core build. Each DPU
agent must self-register through `DiscoverMachine` and receive its machine
certificate from Core. Before registration, Site Explorer must create the DPU
interface from BMC DHCP/Redfish discovery. The DPU operating-system NIC must
obtain its Core-owned admin address through NICo DHCP and fetch its interface
ID, generated agent configuration, and trust root through NICo PXE/cloud-init.
Tower must neither observe nor pass that bootstrap identity. Core must
authenticate `DiscoverMachine` by the DHCP-owned request source with insecure
discovery disabled. Expected Machines are declared through NICo REST and
distinct BMC guests enter through NICo DHCP and Site Explorer; later host
lifecycle transitions use PXE/scout. Tower must not synthesize machine rows,
associations, or certificates. Tower must create targeted instances through
REST only after two real guest-discovered host/DPU pairs are ready. The current
BMC tier stops after association because `Ready` requires the later PXE/scout
lifecycle. NICo DNS, NTP, and PXE endpoints are already live on dedicated OOB
VIPs so DHCP advertises real services; the PXE endpoint receives boot artifacts
and scout only in that later phase. Core owns `ManagedHostNetworkConfig`; the
agents fetch, submit through NVUE, and acknowledge it. Tower never extracts VNI
intent to program a DPU.

Generic QEMU cannot run production BlueField HBN. Each DPU therefore implements
the agent-facing NVUE HTTPS contract and projects the submitted host-access VLAN
and VNI onto real OVS. This is an explicitly behavioral HBN/hardware boundary,
not an agent replacement. The first proof remains local to one physical host;
cross-host placement is a later tier.

- Pin a tested NICo commit and record its Kubernetes, container runtime, CNI,
  Helm, Helmfile, DPF, DOCA, and container-image expectations in `SOURCES.md`.
- Bake the pinned checkout and checksum-verified deployment tools into a tower
  image. The tower starts after all three controllers, polls until exactly three
  Kubernetes nodes are Ready, and owns the Helm lifecycle and acceptance gate.
- Provide three schedulable Kubernetes nodes with forwarding and bridge
  netfilter sysctls, cluster DNS, persistent storage, and registry reachability.
- Use MetalLB L2 advertisement initially; BGP mode is a later fabric-fidelity
  tier.
- Allocate reachable VIPs for NICo API, DHCP, DNS, PXE, NTP, SSH console, and
  any DPU-cluster control plane.
- Decide whether NICo images are built in the lab, loaded into K3s, or pushed to
  a local registry. The decision must be reproducible and avoid hidden host
  image state.
- Start with the NICo setup path that skips DPF only for the control-plane
  deployment milestone. Full DPU acceptance must not be claimed while DPF or
  an explicit supported DPU simulation path is skipped.
- Select and pin the NICo VPC virtualization path used by the simulation. The
  test must create VPC and prefix resources through NICo APIs, attach instances
  or simulated host interfaces through the supported workflow, and correlate
  NICo state with observed OVS state inside each DPU VM.

## Implementation phases

1. Capture the pinned NICo revision, supported quick-start prerequisites,
   expected-machine format, discovery fixtures, and minimum useful E2E test
   selection.
2. Implement and accept generic multi-NIC runtime/state/stack support.
3. Prove one host/DPU pair can exchange traffic over its private ordinary L2
   network while the DPU also reaches the separate fabric. Completed by the
   local behavioral-DPU forwarding example; NICo programming remains.
4. Implement native BMC bindings and adapt NICo's BMC mock behavior into
   separate host-BMC and DPU-BMC guest images.
5. Boot the 12 downstream-system VMs plus three separate site-controller VMs
   and verify all independent network and lifecycle boundaries before
   installing NICo.
6. Form the three-site-controller Kubernetes cluster and deploy NICo
   prerequisites plus NICo Core in a reduced control-plane smoke tier.
7. Connect OOB services, register deterministic expected machines, and pass
   host/DPU BMC discovery and pairing using NICo-supported payloads.
8. Enable NICo REST, create a VPC and prefix through its supported API, and
   drive two local OVS DPU adapters with the resulting VNI. Prove fail-closed,
   positive connectivity, deletion, and reconciliation. Completed for the
   explicitly behavioral, single-physical-host tier.
9. Replace direct tower-to-adapter programming with DPU-agent self-registration,
   guest-owned host DHCP/PXE/scout discovery, real managed-host and instance
   allocation, the pinned upstream DPU agent, Core-owned
   `ManagedHostNetworkConfig`, and agent status acknowledgment. Keep only the
   HBN/BlueField boundary explicitly simulated in QEMU. DPU-agent, behavioral
   HBN, BMC discovery, and predicted host/DPU association are live-accepted;
   PXE/scout host provisioning remains.
10. Move remaining control-plane bootstrap and application-level verification
    out of host-side `vm shell` scripts and into idempotent guest/tower services.
    Implemented and live-accepted for the current two-DPU association tier.
11. Build the 12-VM discovery/lifecycle topology and pair its host, DPU, and BMC
   identities through NICo-supported contracts.
12. Place two host/DPU pairs on separate physical hosts, join only their DPU
   underlay with `vm`, create one NICo VPC and prefix, attach both workloads,
   and prove the resulting OVS dataplane and isolation.
13. Add PXE/HTTP boot, power-cycle, reprovision, and recovery scenarios.
14. Add the highest feasible DPU tier: DPF with an accepted simulator, or a
   clearly labeled behavioral DPU-agent/HBN substitute when hardware semantics
   cannot be reproduced by QEMU.
15. Make composed systems an additive stack unit. Add-on stacks reference the
    base `site-controller`, `oob`, and `admin` networks as external networks,
    own one ordinary two-attachment workload network per local host/DPU pair,
    and run a pair-local enrollment VM. Replace tower's fixed system-1/system-2
    arrays with a validated data-driven identity inventory. Because stack
    dependencies do not cross ownership boundaries, the enrollment VM polls
    Kubernetes and NICo readiness before declaring Expected Machines and
    verifying the resulting bidirectional associations.
16. Make setup and teardown idempotent, capture diagnostics, record resource
   sizing, and promote accepted contracts to `docs/`.

## Verification strategy

- Static acceptance tests for exactly 15 core VM declarations: four managed
  roles per system plus three dedicated site-controller nodes, with stable
  MACs, unique identities, and the required networks.
- Stack normalization and dependency tests for all NICs and both BMC bindings
  per system.
- Additive-stack acceptance must bring up a two-system add-on after the base
  stack, prove that every new identity enrolls, tear down and recreate only the
  add-on, and show that the base cluster and its owned external networks remain
  healthy throughout.
- Live L2 tests proving OOB isolation, private host/DPU links, DPU-to-fabric
  reachability, service VIP reachability, MTU consistency, and link failure.
- `kubectl get nodes` must show all three site-controller VMs `Ready` and
  schedulable, and must not include any of the 12 managed-system VMs.
- NICo deployment checks must cover pods, PVCs, jobs, service VIPs, DNS, and
  site-agent/API connectivity rather than checking only Helm release state.
- Redfish contract tests for both BMC types, including inventory, credentials,
  health, power state, reset, and independent failure.
- NICo discovery tests must prove expected-machine matching and correct
  host/DPU/BMC relationships for all three systems.
- NICo VPC tests must correlate API resources and VNI/allocation identity with
  OVS bridges, attachment ports, flows, and tunnel endpoints observed inside
  every participating DPU VM.
- Dataplane acceptance must prove same-VPC traffic between workloads behind
  DPUs on different physical hosts, and must fail before VPC attachment, across
  separate VPCs, and after removal of the owned DPU tunnel state.
- Boot and lifecycle tests must include clean install, idempotent rerun, one
  host reset, one DPU reset, one BMC outage, and full teardown/recreate.
- Failure output must collect `vm inspect`, guest serial logs, Kubernetes
  events, pod logs, NICo state-machine status, and relevant Redfish responses.
- Repository validation remains `go test -race ./...`, `go vet ./...`, shell
  syntax checks, strict stack validation, and `git diff --check`.

## Acceptance criteria

- The example starts exactly three composed four-VM managed systems plus three
  dedicated Kubernetes site-controller VMs, for 15 core VMs total.
- Each system has distinct host, host BMC, DPU, and DPU BMC identities and
  independently correct lifecycle state.
- The three site-controller VMs form a healthy Kubernetes cluster capable of
  scheduling NICo's HA prerequisites. Managed host and DPU VMs are not members
  of this cluster.
- The pinned NICo deployment reaches its documented healthy state with
  reachable service VIPs and no manually pre-existing cluster resources.
- NICo discovers and pairs all three hosts, three DPUs, three host BMCs, and
  three DPU BMCs using stable lab identities.
- A NICo-initiated supported reset or provisioning action changes only the
  intended target VM and the corresponding BMC reports the result.
- Host traffic uses the correct host-facing DPU link and DPU fabric path for
  the accepted fidelity tier.
- Real OVS runs in the DPU VMs, NICo creates and deletes at least one VPC and
  prefix through its supported API, and observed OVS state follows that
  lifecycle.
- Workloads behind DPUs on two physical hosts exchange traffic only after
  joining the same NICo-created VPC; `vm` provides the underlay but does not
  pre-create their tenant L2 segment.
- Clean teardown removes VMs, transient networks, bindings, secrets, and
  generated artifacts according to their documented ownership rules.
- An add-on stack can attach complete systems to the base control networks,
  enroll them without editing the base stack or its tower VM, and be recreated
  independently without adopting or deleting base-owned resources.
- `verify.sh` exits nonzero with actionable diagnostics for every unmet tier.
- The README explicitly distinguishes control-plane deployment, simulated
  discovery, behavioral DPU testing, and any hardware-incomplete workflows.
- Every application-level demonstration runs from tower and uses interfaces
  feasible in production. The host performs only `vm` image/stack lifecycle and
  observes published results; it does not configure guests through `vm shell`.
- No accepted final demonstration has tower extract NICo-owned intent and
  program the DPU directly. Core generates managed-host configuration, the real
  DPU agent consumes it, and NICo observes the agent's acknowledgment before
  declaring the instance ready.

## Risks

- Fifteen guest operating systems plus NICo's full HA prerequisite stack may
  exceed workstation RAM, CPU, and disk before optional gateway and registry
  appliances are added.
- K3s version/CNI behavior may differ from NICo's validated Kubernetes and
  Calico baseline.
- DPF and BlueField provisioning may require hardware contracts that generic
  QEMU cannot emulate, making behavioral DPU acceptance the honest ceiling.
- Four or more networks per system increase TAP/FD/PCI-address and guest naming
  complexity.
- Nested DPU overlay encapsulation over the encrypted `vm` cross-node underlay
  reduces effective MTU and is suitable for functional scale testing rather
  than DPU throughput or offload benchmarking.
- Redfish support sufficient for the existing BMC example is much smaller than
  the inventory, firmware, credential, and update surface NICo explores.
- Container builds and DPU boot artifacts can consume tens of gigabytes and
  require authenticated registries.
- A broad BMC-to-host control bridge would violate the rootless security model
  unless it is tightly scoped and authenticated.
- Long-running state machines make retries, diagnostics, and cleanup as
  important as the happy path.

## Unresolved decisions

- Whether NAT/DHCP/registry functions run on the site-controller nodes or on
  dedicated service appliances beyond the fixed 15 core VMs.
- Whether the Kubernetes distribution remains K3s or moves to NICo's validated
  kubeadm/containerd/Calico baseline.
- Whether the first accepted deployment uses `--skip-dpf`, and which later
  milestone is allowed to remove that flag.
- Whether later lifecycle tiers need Redfish behavior beyond the pinned
  standalone `bmc-mock` host/DPU profiles now used by the distinct BMC guests.
- Whether DPU VMs are x86_64 behavioral appliances or aarch64 guests, and what
  NICo/DPF agent can legitimately run inside them.
- Whether the OOB gateway's production-shaped DHCP relay is also sufficient
  for PXE/HTTP boot, or that later tier needs additional relay/routing policy.
- Whether local workload networks need an optional `paired` or
  `max_attachments: 2` validation constraint. An ordinary owned L2 network is
  already sufficient for the datapath, so this is topology validation and YAML
  ergonomics rather than a new network backend.
- Whether the lab builds NICo images from source, consumes published images,
  or supports both through explicit modes.
- What minimum NICo upstream E2E test subset defines success before adding
  destructive provisioning and sanitization flows.
- Whether TPM, UEFI variable persistence, IPMI/SOL, virtual media, firmware
  update, and secure-boot emulation are required for the first full tier.
- Whether a repeated `systems:` stack abstraction is justified or explicit 12
  VM YAML remains preferable for transparency.

## Primary references

- [NICo overview](https://docs.nvidia.com/infra-controller/documentation/overview/what-is-nico)
- [NICo architecture and DPU agent](https://docs.nvidia.com/infra-controller/documentation/architecture/overview-and-components)
- [NICo IP pools and VPC VTEP addressing](https://docs.nvidia.com/infra-controller/documentation/provisioning-day-0/ip-and-network-configuration)
- [NICo quick start](https://docs.nvidia.com/infra-controller/documentation/getting-started/quick-start-guide)
- [NICo prerequisite installer](https://github.com/NVIDIA/infra-controller/tree/main/helm-prereqs)
- [NICo QEMU PXE development notes](https://github.com/NVIDIA/infra-controller/blob/main/docs/development/vm_pxe_client.md)
- [DOCA VPC OVN service](https://docs.nvidia.com/networking/display/dpf25101/doca-vpc-ovn-service)
