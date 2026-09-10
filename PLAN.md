# NICo DPF lab redesign plan

Status: execution in progress, authorized by the repository owner on 2026-09-07.

## Objective

Run the pinned upstream DPF and NICo core software without downstream source
patches or behavior-skipping flags. Accommodations for generic QEMU must exist
only at an explicit hardware or firmware boundary and must have observable,
stateful behavior. Build all deterministic cluster construction and
configuration into the final example-owned NICo DPF lab image. The lab must not
report success for work that neither DPF nor an explicit hardware model
performed.

## Decisions already made

1. The downstream DPF `dpuagent` patch is unacceptable and must be removed.
2. The DPF agent must not be invoked with `--skip-*` options to bypass its
   provisioning stages.
3. Downstream source-code patches to NICo or DPF core components are forbidden
   unless the user explicitly authorizes the specific patch. The current
   `bmc-mock` patch set is the explicit exception. This rule does not prohibit
   `kubectl patch`; runtime Kubernetes API changes are evaluated by ownership
   and behavior instead.
4. Network, DNS, containerd, OVS, kernel-command-line, and Kubernetes
   configuration are software responsibilities. The DPF agent must own them
   unless upstream DPF explicitly assigns them elsewhere.
5. Generic-QEMU differences may be handled only at hardware or firmware
   interfaces, such as Redfish, device discovery, firmware configuration,
   representors, or reboot/power control.
6. A hardware shim must implement the narrow contract the real software calls.
   It may not alter DPF/NICo API objects, inject success status, or silently
   accept unsupported operations.
7. Example-specific shim and proxy layers must be Go binaries rooted at
   `examples/nico-local-dpf/src/<binary-name>/`. In particular, the replacement
   `mlxprivhost` hardware shim and the BMC mock proxy belong there. Shell remains
   suitable for orchestration, not behavioral emulation.
8. Put as much deterministic cluster construction and setup as possible into
   the final example-owned NICo DPF lab image build. Only configuration that
   genuinely depends on a particular runtime instance belongs at first boot or
   enrollment. Unclear placements must be brought back to the user.
9. Every removed bypass and every new hardware boundary requires a regression
   test that fails against the old behavior and passes with the replacement.
10. Deploy as much of the real NICo and DPF stack as possible. Building pinned
    upstream source is acceptable; changing that source is not.
11. The example starts with a ready NICo deployment and unenrolled bare
    hardware. Enrollment and subsequent operation must follow the same public
    interfaces a lab owner would use to onboard new servers.
12. Example-owned runtime components are isolated. They may communicate with a
    real component through its production interface, or with generic vmctl
    hardware transport, but must not depend on private APIs exposed by another
    example component. Passing an attached medium across a modeled hardware
    boundary is not direct component communication.
13. A one-shot example Go binary running as root may create modeled hardware
    files under `/run` and bind-mount them onto the relevant sysfs locations.
    This is the approved mechanism for presenting hardware discovery metadata;
    it does not authorize a long-running behavioral emulator.

## Placement rules

The intended source layout for example-owned executables is:

```text
examples/nico-local-dpf/
  src/
    mlxprivhost/
      main.go
    <bmc-proxy-binary-name>/
      main.go
    <other-hardware-or-firmware-shim>/
      main.go
```

Shared Go packages used only by these binaries may live under
`examples/nico-local-dpf/src/internal/`. A component moves into `library/` only
when it is a generic vmctl facility rather than behavior specific to this
example.

The core-code `internal/clients/` process-boundary rule does not apply to
example-owned binaries. An example hardware or firmware adapter may invoke the
production command-line tools that form its explicit contract directly from
its own `src/<binary-name>/` package.

Example binaries must be independently deployable. Shared source packages are
allowed, but one running example binary must not require another running
example binary's private socket, HTTP endpoint, state directory, or file
format. Interactions must use a production protocol such as Redfish, DHCP,
OCI/Kubernetes, a production command-line contract, or a generic vmctl
power/media boundary.

The image-build default is:

- build and deploy the Kubernetes distributions, operators, controllers,
  charts, CRDs, registry content, example proxy binaries, and deterministic
  site configuration in the example image;
- do not rebuild, redeploy, or rewrite those components during first boot;
- reserve runtime work for VM-instance identity, state that cannot be cloned,
  registering Expected Machines through the public NICo API, and transitions
  triggered by actual discovery or provisioning.

Certificates, certificate-dependent trust, and other expiring or
address-bound signed payloads are regenerated at launch so the deployment
remains portable across changes in address and time. This is not secret
rotation; the lab credentials are non-secret. Site resources,
`DPFOperatorConfig`, `DPUCluster`, and other deterministic deployment
configuration belong in the image build. Expected Machines do not: creating
them is part of the lab-owner onboarding exercise.

## Removed unacceptable path (historical)

The pre-overhaul build and boot path violated the target design in two layers:

1. `examples/nico-local-dpf/dpu/build-dpf-agent.sh` downloads DPF v26.4.0,
   applies `nico-local-qemu-dpuagent.patch`, and compiles a locally modified
   `dpuagent`.
2. `examples/nico-local-dpf/dpu/nico-local-dpf-dpu-agent.conf` replaces the
   upstream service command and adds ten `--skip-*` options.

The old DPU image then preconfigured several things the agent was told to skip.
That transferred lifecycle ownership from DPF into example-specific first-boot
code while still presenting the result as DPF provisioning. Those patches,
service overrides, and skip arguments have been removed.

The affected stages are:

| Stage | Former treatment | Required owner |
| --- | --- | --- |
| Network configuration | Skipped; partly configured by image first boot | DPF agent |
| DNS configuration | Skipped | DPF agent |
| containerd configuration | Skipped; partly configured by image first boot | DPF agent |
| Scalable-function configuration | Skipped | Hardware model plus DPF agent |
| VF MAC configuration | Skipped | Hardware model plus DPF agent |
| NVConfig | Added downstream skip flag | Firmware model plus DPF agent |
| DPU mode | Added downstream skip flag | Firmware model plus DPF agent |
| OVS raw script | Skipped | DPF agent operating real lab OVS state |
| Kernel command line | Skipped | DPF agent |
| Reboot-method discovery | Skipped | Firmware/BMC model plus DPF agent |

## Target flow

```text
example image build
  -> ready NICo, DPF, registry, and site infrastructure
lab owner
  -> registers previously unknown bare hardware through NICo's public API
NICo and DPF controllers
  -> standard Redfish/BFB provisioning request
  -> example BMC proxy translates only the missing hardware behavior
  -> generic vmctl transport attaches the resulting provisioning medium
  -> explicit DPU firmware model consumes the medium without contacting the proxy
  -> DPF-produced configuration reaches the DPU
  -> unmodified upstream dpuagent starts with upstream arguments
  -> ordinary OS configuration runs normally
  -> hardware calls reach narrow hardware/firmware adapters
  -> the agent performs kubeadm enrollment
  -> DPF observes the real resulting node and service state
```

There must be no downstream branch inside `dpuagent`, no local `ShouldSkip`
behavior, and no example-owned process that marks a DPF resource successful.
There must also be no private proxy-to-firmware-shim control path.

## Execution plan

### Phase 0: Fix the image-build/runtime boundary

- Confirm the final example directory and image name in Decision D7.
- Inventory every action currently performed by the reusable control-plane
  builds, the final lab image build, first boot, `prepare.sh`, and `enroll.sh`.
- Classify each action as deterministic image construction or required runtime
  transition.
- Present every uncertain placement to the user before moving it.
- Move approved static cluster construction into the example lab image build,
  using supported configuration inputs rather than source patches.
- Build the ready NICo/DPF deployment, site resources, DPF configuration,
  service wiring, and registry content into the example lab image.
- At launch, regenerate certificates, certificate-dependent trust, and any
  expiring or address-bound signed payloads required for the runtime addresses
  and current time; do not redeploy the cluster or rotate lab credentials to do
  so.
- Keep Expected Machine creation and hardware enrollment out of the image so
  the runtime workflow remains the lab owner's public onboarding path.
- Reduce first boot to instance-only initialization and reduce enrollment to a
  client of public NICo interfaces plus observation of real controller state.

Exit gate: the plan contains an approved build/runtime ownership table, and no
runtime script recreates deterministic cluster state already known at build
time.

### Phase 1: Establish the unmodified-agent baseline

- Inventory the exact v26.4.0 agent stages, their order, external commands,
  device paths, sysfs/netlink interactions, configuration inputs, and reboot
  transitions.
- Record which `--skip-*` flags are upstream and which two were added locally.
- Change the build experiment to compile the checksum-pinned v26.4.0 source
  without applying any patch.
- Start the agent with its DPF-generated arguments and no `--skip-*` options.
- Capture the first genuine failure and its observable prerequisite. Do not
  suppress it or move to the next failure until its owner is classified.
- Produce an ownership matrix with one of three classifications for every
  prerequisite: DPF-owned software, base-OS prerequisite, or missing
  hardware/firmware behavior.

Exit gate: the exact upstream execution path and first missing boundary are
reproducible without modifying upstream source.

### Phase 2: Return software configuration to DPF

- Remove DPU first-boot configuration that races with or substitutes for agent
  stages, beginning with final network, DNS, containerd, OVS, and kernel
  configuration.
- Put only the prerequisites a physical BFB would contain into the BFB-produced
  DPU OS artifact: packages, enabled platform services, writable configuration
  locations, and stable boot-time device discovery. Do not place that configured
  OS on the target DPU disk before provisioning.
- Ensure the configuration delivered by DPF remains the sole source of
  per-DPU identity, cluster endpoints, credentials, and kubeadm material.
- Prove that a changed DPF input changes the resulting guest configuration
  without rebuilding the DPU image.

Exit gate: every non-hardware stage runs successfully under the unmodified
agent and its output can be traced to DPF input.

### Phase 3: Implement missing hardware and firmware boundaries

For each remaining upstream-agent failure:

1. Capture the exact production-facing request made by the agent.
2. Identify the real boundary being addressed: command-line utility, Redfish,
   netlink/sysfs device, representor, firmware state, or power/reboot action.
3. Implement only that contract in an explicitly named hardware/firmware
   adapter compiled as a Go binary under
   `examples/nico-local-dpf/src/<binary-name>/`.
4. Reject unknown arguments, devices, transitions, and malformed requests.
5. Persist state when the real hardware would persist it.
6. Project accepted operations into observable Linux/QEMU state where possible.
7. Add positive, negative, restart, and failure-propagation tests.
8. Confirm the adapter has no private runtime dependency on another example
   binary.
9. Re-run the unmodified agent to discover the next boundary.

Likely boundaries to investigate, not pre-approved implementations:

- MST/BlueField device identity used by `mlxconfig` and `flint`.
- Zero-trust DPU-mode operations used through `mlxprivhost`.
- PF, VF, scalable-function, and representor discovery and configuration.
- Firmware-backed reboot-method discovery.
- The relationship between Redfish boot state, ConfigCd, and the target DPU.

The first preferred replacement for the removed DPU-mode patch is a strict Go
`mlxprivhost` executable installed at the production command path in the DPU
image. It must implement the exact upstream invocation, validate the device and
arguments, persist the modeled firmware state, and reject everything else.

An adapter that merely exits zero is not acceptable. Each accepted operation
must either cause an observable state transition or return an explicit
unsupported error.

Exit gate: the unmodified agent completes every stage without skip flags, and
tests prove that removing or breaking any required hardware adapter makes the
corresponding stage fail.

### Phase 4: Delete the downstream agent machinery

- Delete `nico-local-qemu-dpuagent.patch`.
- Delete the systemd `ExecStart` override that adds the skip flags.
- Remove the patch application and patch-specific tests from
  `build-dpf-agent.sh`.
- Remove the example-specific patched-agent Packer input and temporary-file
  plumbing.
- Use an unmodified, integrity-pinned upstream agent artifact built through the
  upstream release path or from checksum-pinned source without modifications.
- Add a repository policy test that rejects:
  - source patch application to NICo or DPF core components other than the
    explicitly authorized `bmc-mock` exception;
  - any `--skip-*` argument in the DPF example;
  - replacement of the upstream DPF agent command with an example binary.

Exit gate: no DPF agent source patch, patched binary, service override, or skip
argument remains in the build or runtime path.

### Phase 5: Remove adjacent control-plane compensations

Audit the rest of the example under the same ownership rule. In particular:

- Replace the host-side `DPUServiceNAD.resourceType=veth` rewrite with a
  hardware-resource model that lets unmodified DPF select its normal resource.
- Determine whether the manual Argo CD Multus `kubectl patch` is a deterministic
  orchestration fix or a hidden controller bypass; `kubectl patch` is allowed,
  but the ownership still must be correct.
- Replace the Python compatibility proxy with independently deployable
  example-owned Go binaries under
  `examples/nico-local-dpf/src/<binary-name>/`.
- Remove fabricated Redfish fields from the BMC proxy unless each one is
  explicitly accepted as part of the BMC/firmware model.
- Limit DPF-specific `SimpleUpdate` interpretation to the example BMC proxy's
  modeled Redfish/firmware boundary. It may create provisioning media through
  generic transport but must not call the DPU firmware consumer.
- Audit `nico-dpu-agent-dpf-host-flint.patch` separately. A chart/source patch
  used to expose a hardware shim violates the target architecture; prefer a
  standard image, device, socket, or filesystem boundary owned by the hardware
  model.
- Keep generic target-scoped power and removable-media transport in `vmctl`;
  keep DPF-specific interpretation out of `vmctl` and generic BMC code.
- Eliminate runtime example-to-example control paths. In the provisioning
  path, the BMC proxy may interpret a real Redfish request and create media
  through generic vmctl/BMC transport; the DPU firmware model independently
  observes and consumes the attached medium.
- Prefer configuring a real TLS-capable registry during the example image build
  over retaining an example registry proxy solely to repair runtime deployment
  configuration.

Exit gate: remaining example accommodations are documented hardware/firmware
models or ordinary orchestration waits, never upstream-controller mutations.

### Phase 6: Make the BFB lifecycle honest

The current proxy discards `install.bfb` and attaches only `bf.cfg` to a
preinstalled DPU OS. That must not remain implicit.

Implement the bare-DPU installation model from Decision D3 and test the complete
transition from `SimpleUpdate` through the subsequent boot. The proxy must not
discard the BFB, and the initial DPU target must not contain an already
configured substitute for the resulting installed OS.

Exit gate: observed disk/configuration state agrees with the documented model,
and the test proves which component consumed both the BFB and `bf.cfg`.

### Phase 7: Regression and end-to-end gates

Required static regressions:

- No downstream source patch is applied to NICo or DPF core components except
  the explicitly authorized `bmc-mock` patch set.
- No DPF `--skip-*` flag appears in the example.
- No example systemd unit replaces the upstream `dpu-agent.service` command.
- No DPF resource status is written by an example helper.
- No temporary/bootstrap VM is used to extract build artifacts.
- Every example-owned behavioral shim or proxy is a Go binary under
  `examples/nico-local-dpf/src/<binary-name>/`.
- No running example component depends on another example component's private
  API or state.

Required behavioral regressions:

- The unmodified v26.4.0 agent configures network, DNS, containerd, OVS, and
  kernel state from DPF input.
- Hardware adapters receive the exact upstream calls and reject deviations.
- Adapter state survives the same restart boundary as the modeled hardware.
- Adapter failure is visible as an agent/DPF failure rather than a false Ready
  state.
- All three DPU nodes enroll through the DPF-generated kubeadm path.
- All three initially empty host disks are installed through NICo's real PXE
  path rather than an example-owned preinstalled host image.
- DPF services schedule without rewriting their requested resource type.
- Power and removable media remain confined to the stack-declared BMC target.
- Enrollment begins with a ready NICo deployment and previously unenrolled
  hardware, using the same public interface documented for a lab owner.
- Two NICo-provisioned tenant nodes exchange application traffic with `curl` or
  `nc` over the intended DPF/HBN-managed dataplane.

Run focused tests locally first. A Spark deployment and full E2E run happen only
after those tests pass and after the user directly authorizes that deployment.

### Phase 8: Documentation and cleanup

- Rewrite the architecture documentation around component ownership rather
  than around accumulated workarounds.
- Name every remaining hardware/firmware model and state what production
  interface it implements.
- Delete stale patch, bootstrap-stack, skip-flag, and preinstalled-provisioning
  claims from tests and documentation.
- Document known fidelity limits without describing them as completed DPF
  behavior.

## Decision details

### D1: Scope of the no-patch rule — decided

No downstream source-code patch may be applied to NICo or DPF core components
without the user's explicit authorization. The current `bmc-mock` patch set is
the exception. The rule includes the current DPF `dpuagent` source patch and
`nico-dpu-agent-dpf-host-flint.patch`; both must be removed. It does not ban
`kubectl patch` or other supported Kubernetes API updates.

### D2: Source of the unmodified DPF agent — decided

Building pinned upstream source is acceptable. Use the upstream DPF release
recipe or build the checksum-pinned source unchanged, and verify the source and
artifact identity. The agent belongs in the DPU OS artifact installed by the
provisioning flow; it is not an example replacement executable and must run
under its upstream service definition. Determining the exact upstream packaging
path is technical discovery, not permission to invent another delivery path.

### D3: BFB installation fidelity — decided

The example begins with bare DPU hardware. DPF's selected BFB and `bf.cfg` must
drive provisioning rather than being discarded in favor of an already
configured DPU disk. The example BMC proxy may extract the real DPU provisioning
request and create the removable media required by the modeled hardware.
Generic vmctl/BMC transport attaches that medium. The firmware-side consumer
discovers it as hardware and does not call, or receive a private callback from,
the proxy.

### D4: BlueField hardware-model strategy — decided

Provide real Linux netdevices and real OVS behavior wherever generic QEMU and
the guest kernel can represent them. Where a physical BlueField firmware or
utility boundary is unavailable, implement the exact production-facing
contract as a strict stateful Go binary in the example. The first such binary
is `examples/nico-local-dpf/src/mlxprivhost/`; the same rule applies to
NVConfig, MST, PF/VF/SF, representor, and reboot behavior discovered while
running the unmodified agent.

The modeled sysfs surface may be assembled once at DPU initialization by a Go
binary running as root. It may create ordinary files and symlinks beneath
`/run`, preserve real kernel devices in a mirrored tree, and recursively
bind-mount that tree over only the required sysfs directories. The resulting
mounts are boot-scoped and must be reconstructed after reboot. This approval is
for discovery metadata layered over real Linux netdevices; it does not permit
a resident process that fakes NICo, DPF, NVUE, HBN, or dataplane behavior.

The exact shim inventory is determined empirically from upstream calls. A new
source patch or skip flag is never an alternative.

### D5: BMC proxy architecture — decided

The BMC mock proxy is an independently deployable example-owned Go binary under
`examples/nico-local-dpf/src/<binary-name>/`. It may:

- forward real Redfish traffic to the dynamically addressed modeled BMC;
- implement only Redfish hardware behavior absent from `bmc-mock` and required
  by the real NICo/DPF callers;
- extract the exact DPU provisioning request and create the removable medium
  that represents the modeled BMC/firmware action;
- use the generic target-scoped BMC/vmctl power and media boundary.

It must not call a DPU firmware shim or another example component's private API.
The DPU independently consumes the attached medium. Registry TLS is not a BMC
responsibility: configure a real registry endpoint in the image when possible,
or use a separate independently deployable Go proxy only if the real stack
requires one.

The exact Redfish endpoints and fields are discovered from real client traffic
and implemented only when needed; they do not require a design exception.

### D6: Static-build boundary — decided

Build these deterministic items into the final example lab image:

- the real NICo and DPF deployments, operators, controllers, CRDs, and charts;
- registry content and supported chart-repository configuration;
- final site topology, bridges, service addresses, and Multus attachments;
- NICo site resources and DPF enablement;
- `DPFOperatorConfig` and `DPUCluster`;
- example Go binaries, service definitions, and stable deployment wiring.

Keep these as runtime lab-owner actions or controller transitions:

- registering Expected Machines through NICo's public API;
- discovering the previously unenrolled BMCs, hosts, and DPUs;
- BFB provisioning, power, reboot, and removable-media transitions;
- DPU agent enrollment and subsequent controller-owned reconciliation.

Regenerating expiring or address-bound signed material is launch-time work under
Decision D12. Discovery starts active under Decision D13. Neither changes this
static/runtime placement.

### D7: Final example name and location — decided

Keep the existing `examples/nico-local-dpf` lab and its existing naming. The
earlier “nico-bpf-lab” wording referred to this lab and does not authorize a
rename.

### D8: Shim inventory and placement — decided

Every example-specific behavioral shim or proxy becomes an independently
deployable Go binary under `examples/nico-local-dpf/src/<binary-name>/`.
Candidates to validate against real upstream calls include:

- `mlxprivhost`;
- NVConfig/`mlxconfig` behavior;
- `flint` firmware inventory;
- the NVUE hardware endpoint;
- the BMC mock Redfish proxy;
- ConfigCd/firmware-media consumption;
- DHCP firmware-identity adaptation.

Retain only generic target-scoped power and removable-media transport in
`library/` and `internal/`. The final list is produced by running the real
components and observing missing hardware boundaries, not by preemptively
inventing shims.

### D9: End-to-end acceptance boundary — decided

Completion requires the complete configured real NICo/DPF service set,
including HBN, SF/representor resources, DHCP, FMDS, and the intended dataplane.
A node-level DPU Ready result is necessary but not sufficient.

### D10: OOB network scope — decided

Split the current combined network into a control-plane `admin` network and a
hardware-facing OOB `underlay` network. This follows NICo's conventional DPU
site model: an `admin` segment plus one or more `underlay` segments, with host
BMCs, DPU BMCs, and DPU OS OOB interfaces served from the underlay. The DPU BMC
and DPU OS may share the same underlay in this lab.

References:

- <https://docs.nvidia.com/infra-controller/documentation/provisioning-day-0/ip-and-network-configuration>
- <https://github.com/NVIDIA/infra-controller/blob/main/docs/architecture/overview.md>

The approved stack shape is now explicit in `examples/nico-local-dpf/vm.yaml`:
the control plane attaches to admin, OOB, and fabric; each host attaches to
admin and its private host link; each DPU attaches to OOB, fabric, and its
private host link; and each BMC attaches only to OOB. No stack schema field or
field meaning was changed.

### D11: Initial host state — decided

Tenant hosts also begin with empty disks. NICo's real PXE flow must discover and
install them; a preinstalled example host OS is not an acceptable substitute.
The DPU and host therefore both begin as unenrolled bare hardware behind their
modeled BMCs.

### D12: Launch-time signed-material lifecycle — decided

Regenerate serving certificates, certificate-dependent trust, and every other
signed payload whose validity period or embedded runtime address would make a
cloned image expire or bind it to the build environment. This is launch-time
portability work because addresses and time change; it is not secret rotation
and does not make first boot the owner of cluster deployment. Lab credentials
are non-secret and need not be rotated. Phase 0 must inventory the exact signed
artifacts rather than treating all credentials as one lifecycle.

### D13: Discovery activation and owner interface — decided

The real discovery services start active with the NICo deployment. Retain an
idempotent `enroll.sh` as a transparent convenience client that performs the
lab owner's workflow using only documented public NICo APIs. It must not shell
into the control plane or invoke private example services. The README must also
show the underlying owner-visible operations rather than presenting the helper
as a hidden control path.

### D14: Owner journey and operational acceptance — decided

The core owner journey follows NICo's documented Day 0 and Day 1 lifecycle:

1. Launch the image and receive a ready NICo/DPF deployment with real discovery
   services already active.
2. Register the previously unknown bare systems as Expected Machines through
   NICo's documented public API, directly or through the transparent
   `enroll.sh` convenience client.
3. Observe NICo discover and ingest the hardware, DPF install and configure each
   DPU from its BFB and `bf.cfg`, and NICo PXE-install each initially empty host
   until the machines reach the documented ready state.
4. Create a tenant instance through NICo's public API. This must exercise NICo's
   real machine claim, host OS installation, networking, and security lifecycle
   rather than an example-owned shortcut.
5. Prove that two NICo-provisioned tenant nodes can exchange application traffic
   with `curl` or `nc` over the intended DPF/HBN-managed dataplane.

After the core Day 0/Day 1 journey is working, extend acceptance with a later
Day 2 phase that releases, sanitizes, and reassigns a tenant host.

Firmware acceptance uses deliberately modeled inventory at the hardware or
firmware boundary. The example does not need to flash real firmware. The
synthetic inventory still must be returned through the production interface and
must be internally consistent enough for the real NICo/DPF callers to exercise
their inventory and baseline logic.

The following are implementation evidence, not extra steps the owner must
manually perform: Redfish inventory calls, DPU BFB consumption, host PXE,
controller reconciliation, DPU-agent enrollment, HBN deployment,
SF/representor creation, DHCP and FMDS health, and target-confined power/media
transport. Tests must observe these effects without asking the owner to invoke
example-private APIs, `vm`, or a guest shell.

A separate owner-requested host or DPU power operation after provisioning is not
a critical acceptance action and is not required. Tests still verify the real
power transitions that NICo/DPF request during onboarding, including correct
target confinement and failure propagation.

## Decision log

Record agreed choices here before implementation so later work cannot silently
reintroduce a bypass.

| ID | Status | Decision | Date |
| --- | --- | --- | --- |
| D0 | Decided | No patched DPF agent and no DPF-agent skip flags | 2026-09-07 |
| D1 | Decided | No NICo/DPF core source patches; current `bmc-mock` patch set excepted; `kubectl patch` allowed | 2026-09-07 |
| D2 | Decided | Build pinned upstream source unchanged through its real artifact path | 2026-09-07 |
| D3 | Decided | Begin with bare DPU hardware and consume DPF's BFB plus `bf.cfg` | 2026-09-07 |
| D4 | Decided | Real Linux devices first; strict example Go binaries for unavailable hardware/firmware contracts | 2026-09-07 |
| D5 | Decided | Isolated example Go BMC proxy may create media through generic transport; no proxy-to-firmware-shim API | 2026-09-07 |
| D6 | Decided | Static deployment/site infrastructure is built into the image; only instance-dependent state and owner/controller lifecycle transitions occur at runtime | 2026-09-07 |
| D7 | Decided | Keep the existing `examples/nico-local-dpf` lab and naming | 2026-09-07 |
| D8 | Decided | Every example behavioral shim/proxy is an isolated Go binary under `src/<binary-name>` | 2026-09-07 |
| D9 | Decided | Complete real NICo/DPF service set and dataplane must be healthy | 2026-09-07 |
| D10 | Decided | Separate NICo admin from the hardware-facing OOB underlay, following NICo's conventional DPU site model | 2026-09-07 |
| D11 | Decided | Tenant hosts and DPUs both begin with empty/unconfigured target disks | 2026-09-07 |
| D12 | Decided | Regenerate expiring/address-bound signed material at launch for portability; lab credentials are non-secret and do not rotate | 2026-09-07 |
| D13 | Decided | Discovery starts active; idempotent owner helper uses only documented public NICo APIs | 2026-09-07 |
| D14 | Decided | Core journey covers Day 0/Day 1 plus two-node `curl`/`nc`; modeled firmware inventory is sufficient; Day 2 reuse follows later; no separate owner power operation is required | 2026-09-07 |
| D15 | Decided | Root-run one-shot Go initialization may create `/run`-backed modeled hardware files and bind-mount them into sysfs; long-running behavioral emulation remains forbidden | 2026-09-08 |

## Execution controls

- Do not implement an open decision by assumption. Record the user's choice in
  this file first.
- Do not add a downstream source-code patch to a NICo or DPF core component
  without the user's explicit authorization. The current `bmc-mock` patch set
  is the only standing exception. `kubectl patch` is allowed.
- Do not add or change stack YAML fields without presenting the exact schema
  and receiving explicit approval.
- Do not use direct Packer, QEMU, or `qemu-img` commands; use repository `vm`
  workflows.
- Do not perform Git operations unless the user's current message explicitly
  authorizes the exact operation.
- A phase is complete only when its exit gate and regressions pass. A green
  final Ready state alone is not evidence that ownership is correct.

## Implementation ledger

- Removed the downstream DPF-agent source patch, local patched-agent build,
  systemd command replacement, and DPF-agent `--skip-*` arguments.
- Removed the NICo deferred-DPF-activation source patch and configured the
  image-time DPF installation with the lab's final DPF endpoints.
- Removed the NICo DPU-agent Helm chart patch. The example's `flint` firmware
  model is now included in the example-built agent image without modifying the
  upstream chart.
- Replaced the combined Python proxy with independent Go `bmc-proxy` and
  `registry-proxy` binaries under the example `src/` tree.
- Added strict Go models for `mlxprivhost`, `mlxconfig`, `mlxfwreset`,
  `mlnx-sf`, `mlxdevm`, `devlink`, and the required MST/sysfs hardware surface.
- Removed the `DPUServiceNAD.resourceType=veth` rewrite. DPF now retains its
  requested hardware resource type.
- Moved virtual-hardware OVS adaptation to an explicit, image-time Kubernetes
  configuration of the DPU flavor; because `DPUFlavor.spec` is immutable, the
  image build force-replaces that one pre-enrollment object under the stable
  NICo-created name instead of attempting an illegal in-place patch. NICo's
  create-only restart path then reuses it, and the DPF agent still executes and
  reports the resulting real Linux OVS operations.
- Changed the DPF convenience enrollment path so Expected Machines are created
  through the public NICo REST API without a guest-shell configuration step.
- Changed example workflows to use the installed `vm` client and verify that it
  matches the running user daemon before real VM operations.
- Split the stack into control-plane admin, hardware-facing OOB underlay,
  fabric, and three private host-link networks. Host and DPU targets now begin
  with empty qcow2 disks and one-shot network boot rather than preinstalled
  example operating systems.
- Build and flatten the example-owned DPU and host OS artifacts, publish them
  into the final lab OCI artifact image, and configure the real DPF BFB and
  NICo host-OS selections during final image construction.
- Added a DPF-only BFB software-inventory trailer before content hashing so the
  unmodified DPF BFB controller validates the same qcow2 object installed by
  the firmware model.
- Added isolated Go `bmc-proxy`, `firmware-installer`, and `firmware-media`
  boundaries for the exact Redfish SimpleUpdate, generic ConfigCd transport,
  empty-disk installation, and installed-OS `bf.cfg` consumption flow. The
  proxy resets through Redfish and never calls the firmware consumer.
- Replaced the DPF image's remaining embedded Python DHCP relay fallback with
  the strict example Go relay. The PXE-only sibling retains a separate legacy
  manifest.
- Moved deterministic site, DPF, registry, service, BFB, and OS configuration
  into the final image. First boot is limited to runtime bridges, cloned-image
  certificate/signed-material refresh, network attachment, and service
  activation; enrollment creates Expected Machines only through NICo REST.
- Added public REST tenant provisioning and bidirectional two-host HTTP
  acceptance over the DPF-managed VNI, plus checks for real DPF BFB selection,
  DPU media consumption, services, power confinement, and restart recovery.
- Focused DPF ownership and lifecycle regressions pass locally. Full Spark E2E
  validation remains in progress; it is not complete until every Phase 7 gate
  passes and the disposable stack has been removed.
- Treat VM images like Docker images. A child build consumes an already-built
  parent image; it does not inspect the parent's source and does not rebuild the
  parent automatically when that source changes. Whenever a parent image's
  source or generated inputs change, explicitly rebuild that parent with a
  shell command before rebuilding its descendants. In the current E2E, the
  changed `vm-bmc-virsh` therefore requires manually rebuilding `library/bmc`
  before rebuilding the NICo DPF control-plane image. This is expected image
  dependency behavior, not a vmctl core or reusable-library planner change.
- Added an immutable-DPUFlavor regression after the first changed final-image
  build exposed the former in-place patch. The test rejects that old operation,
  requires replacement without API-server metadata, and proves a second run is
  a no-op.
- Corrected the DPF BFB selector after the next Spark build reached the real
  NICo site ConfigMap. BF3 is always active and may already have an explicit
  upstream `bfb_url`; the example now replaces only that URL with its published
  immutable artifact, preserves every NICo-owned deployment setting and
  service override, and remains idempotent when the BF3 table was absent or
  already present.
- Corrected static host-OS registration after Spark reached the real NICo REST
  policy. The final image now enables the Site's image-OS capability and creates
  the real provider IP-block Allocation before registering the tenant-owned OS;
  NICo itself therefore creates the required Tenant/Site association. The OS
  request uses real cloud-init `userData` rather than deprecated `tenantId` and
  `isCloudInit` input hints, REST failures retain their response body, and a
  focused regression proves the whole sequence is idempotent.
- Corrected cloned-image authentication ordering after Spark preserved NICo's
  401 response. NICo REST registers the Keycloak issuer only at process start,
  while its `/readyz` can succeed after an early JWKS-registration failure.
  Final-image setup now waits for Keycloak and replaces the REST pod before any
  static API calls; the regression enforces that order and REST diagnostics now
  identify the failed method and path alongside the response body.
- Corrected the host-OS disk contract after the authenticated NICo request
  exposed its exact validator. The real NICo API receives its supported
  physical-machine `/dev/sda` path, while the example firmware shim alone maps
  installation onto the virtual target's `/dev/vda`; the regression keeps that
  hardware boundary explicit.
- Removed stale registry-listener inputs from the DPF Go DHCP-relay manifest
  after the first cloned-image boot exposed them as required empty template
  values. Registry forwarding belonged only to the retired combined Python
  relay; the DPF relay now declares only the DHCP and PXE inputs its Go binary
  actually consumes, and a regression rejects that cross-component coupling.
- Pinned Keycloak 24's frontend URL to the portable in-cluster service origin
  already registered by NICo REST. Without it, tokens obtained through the
  host-published endpoint encoded Spark's loopback address as their issuer and
  REST correctly rejected them. A retained-lab validation proved that the
  public token now carries the stable issuer and passes the real REST readiness
  probe; the image-time ordering regression covers hostname, Keycloak readiness,
  REST replacement, and static API setup.
- Made disposable-lab teardown unconditional after an in-guest attachment
  rollback left `nico-api` Pending and prevented `down.sh` from reaching stack
  removal. Power-controller and guest-detach failures are now warnings, while
  the supported forced stack removal always runs and owns the command result;
  a fake-client regression covers both cleanup continuation and error
  propagation.
- Made published NodePort readiness bounded and retrying after a fresh image
  build proved that a successful Kubernetes deployment rollout can precede the
  service listener by a few seconds. The regression makes the first two UI
  probes fail before proving that all four published services become ready.
- Repaired the launch-time discovery contract after enrollment found no
  DPUDevices. First boot had not imported `/etc/vm/environment`, so DPF setup
  exited before activating discovery, yet the VM readiness probe ignored its
  ERROR marker and admitted the rest of the stack. First boot now exports the
  runtime environment, readiness requires its explicit ready file, and the PXE
  pod uses the derived artifact image containing `/dpu-image` and `/host-image`
  rather than the incomplete static base. Executed regressions cover all three
  boundaries.
- Made the control-plane's admin, OOB, and fabric bridge membership persistent.
  A retained Spark lab proved the initial imperative wiring was correct, then
  an automatic package upgrade reexecuted systemd and restarted
  `systemd-networkd`; the generic `e*` cloud-init netplan reclaimed the physical
  NICs and isolated every Multus workload from the bare targets. Runtime setup
  now writes MAC-specific `05-vm-nico-*.network` definitions and matching
  bridge `.netdev` files before applying the live topology. A forced networkd
  restart in the retained lab preserved all three masters and restored direct
  Redfish access from NICo API to all six BMCs; a focused regression enforces
  the persistent definitions and their priority over the generic netplan.
- Gate every Spark E2E launch on a complete supervisor and remote-process
  inventory. Before starting a test, confirm that no earlier local tmux session
  is still running and that Spark has no prior example test, preparation,
  image-build, stack-build, or stack-up process tree. After a test completes or
  is stopped, confirm its local supervisor and entire Spark process tree have
  exited before another launch. A disconnected or quiet command is not evidence
  of completion.
- Use the pinned NICo qcow-imager profile's existing `disk-imaging.service` to
  invoke `/opt/forge/disk_imaging.sh`; do not add a second example-owned
  systemd unit. A retained ARM host boot proved that the pinned profile already
  enables the upstream unit from `multi-user.target`. The added
  `nico-local-disk-imaging.service` launched the same Go installer concurrently,
  creating two `qemu-img` writers for one target disk. The lab image build must
  replace only the script and firmware executable behind the existing unit.
- Bake a fixed, nonsecret `vm` / `nico-local` debug login into only the
  `nico-local-dpf` DPU image. Enable password authentication for its console and
  SSH while keeping direct root login disabled; this is disposable-lab
  debuggability, not a reusable DPU image policy.
- Keep the published DPU artifact as NICo's durable BF3 deployment input. A
  Spark run proved that changing the live site ConfigMap during finalization was
  insufficient: first boot's topology Helm upgrade rewrote the ConfigMap from
  its generated values and restored NICo's upstream BFB URL before `nico-api`
  started. Finalization now replaces the running API pod after selecting the
  built artifact so the captured BFB and `DPUDeployment` are aligned. First boot
  reapplies the same selection immediately after the final Helm writer and
  before API activation. NICo retains ownership: its unmodified startup path
  creates the content-addressed BFB and server-side-applies the deployment.
- Treat cleanup success as necessary but not sufficient for the E2E process
  gate. Cleanup 19 removed all 13 VMs but an older, independently orphaned
  `provision-dpf.sh` from 06:24 remained under PID 919724 with only a polling
  `sleep` child. It was terminated explicitly. Before another run, independently
  require both an empty matching process inventory and an empty `vm ps` result.
- Treat DPF's generated `invalid-network` / `invalid-namespace` service
  attachment as a lab topology input defect, not a reason to bypass CNI or
  replace the real NICo DHCP/FMDS services. Filter only that exact placeholder
  from the Argo application values for DHCP and FMDS before their rendered
  DaemonSets are used. Preserve every real service attachment. A retained-cluster
  DHCP restart exposed this because the old pod had survived with the invalid
  annotation while a replacement pod correctly failed CNI setup.
- Rebuild every persisted SF's host-resident representor identity during
  `mlnx-sf --restore`, even when CNI currently owns the paired function
  endpoint. DPU 1 rebooted with allocated SFs and preserved the representor
  netdevices but omitted them from the modeled parent PCI `net/` directory;
  upstream `sriovnet` therefore could not rediscover those representors when a
  service pod was replaced. Do not recreate or move the allocated function
  endpoint; only restore the stable hardware inventory around its representor.
- Spark retained-cluster validation now proves the corrected ARM path for host
  1: AAVMF received deterministic lease `192.168.49.5`, downloaded the exact
  NICo `aarch64/ipxe.efi`, chainloaded iPXE received the same lease, and the
  embedded request reached `/api/v0/pxe/boot` with HTTP 200. NICo reported the
  machine as `Assigned/Ready` and selected exit-to-installed-OS behavior. No
  example installer fallback was armed or served.
- E2E run 20 rebuilt every required parent and reached final control-plane image
  construction, but the `nico-api` pod replacement performed after selecting
  the built DPU image did not become Available within 15 minutes. The failure
  occurred before the BFB-object checks and before any lab stack was launched.
  The transient image-builder VM was then removed by the supported build
  workflow, taking its pod logs with it. Finalization must therefore emit the
  deployment, ReplicaSet, pod, event, and API-container diagnostics whenever
  this rollout fails so a targeted child-image rebuild exposes the root cause.
- Live `kubectl` inspection during the targeted child-image rebuild found the
  replacement API in `CrashLoopBackOff`. Both generated site files started
  with only commented BF3 examples, and the example writer materialized an
  incomplete `[dpf.deployments.bf3]` table containing only `bfb_url`; NICo then
  rejected the table because `flavor_name` was missing. Complete absent or
  partial BF3 tables with NICo's documented built-in `flavor_name`,
  `deployment_name`, and `node_label_key` defaults while preserving explicit
  existing values, and verify all four BF3 fields in every generated site file.
- E2E run 22 reached real DPF BFB installation and exposed a removable-media
  ownership collision: DPF's ConfigCd seed replaced the VM config-drive seed,
  so `/etc/vm/environment` and `vm-first-boot` never reached the installed DPU.
  The example `firmware-media` binary now reads the still-attached CIDATA
  volume, merges its `write_files` and `runcmd` with DPF's exact cloud-config,
  and orders VM hardware preparation before the unmodified DPU-agent install.
  A Go regression verifies both payloads and their execution order.
- The first corrected DPU boot proved that the hardware-init shim created a PCI
  directory and `net/p0` link but omitted the BF3 identity files consumed by
  DPF v26.4 discovery. It now publishes PCI device ID `0xa2dc` and a minimal
  VPD `SN` record sourced from `DPU_SERIAL`; a focused Go regression verifies
  their exact bytes. This remains an example-owned hardware/firmware boundary,
  not a NICo or DPF source patch.
- Keep NICo-managed DPUServiceTemplate chart sources on the example's TLS
  registry proxy (`oci://192.168.49.250:32443/nico`) in the static topology.
  A live API restart rewrote the first-boot compatibility adjustment back to
  the plain-HTTP registry on port 32000, making all four local templates fail
  HTTPS manifest fetches. Static TLS selection makes repeated unmodified NICo
  reconciliation stable; launch-time certificate rotation and controller CA
  injection remain in `provision-lab` for portability.
- A mutable `nico-local-pxe-artifacts` tag must cause an explicit PXE rollout
  even when the tag string is unchanged. The finalizer now restarts `nico-pxe`
  after applying its artifact patch; `imagePullPolicy=Always` then resolves the
  newly published digest before BFB validation.
- Replacing the 8 GiB-requesting NICo API pod with its normal 240-second grace
  created an unschedulable surge pod on the single-node control plane. The
  finalizer now force-deletes that already-selected pod at zero grace before
  waiting for the replacement, matching its stated single-pod restart model.
- The real BF3 flavor reserves 3,072 2 MiB hugepages (6 GiB). The example's DPU
  targets previously inherited the 4 GiB VM default and failed to return from
  the agent's first warm reboot. Each of the three DPU target entries now
  explicitly requests 8 GiB; stacks that omit the field retain their existing
  default and require no migration.
- A retained 4 GiB DPU proved that reducing the hugepage reservation to 2 GiB
  did not repair the post-agent boot. Replacing Ubuntu shim with direct GRUB
  also reproduced the same black screen, excluding shim verification as the
  cause. The installed OS boots before DPF applies the physical BF3 flavor;
  that flavor includes the hardware-specific
  `earlycon=pl011,0x13010000` UART address, and the generated GRUB state does
  not boot on the generic QEMU ARM target. The image-time static flavor
  adaptation now declares no kernel parameters for the virtual hardware, so
  the unmodified DPF agent deliberately skips that inapplicable operation and
  selects `NoAction`. A retained deployment proved the agent then completes
  every remaining operation without a warm reboot.
- DPF's post-agent Redfish validation checks both `DPU_UEFI` and `DPU_BSP`.
  The configurable-firmware BMC mock patch exposed UEFI, BMC, CEC, and NIC but
  omitted BSP, causing the real controller to decode the missing inventory
  response as the wrong JSON shape. Keep this correction in that same distinct
  firmware-inventory patch: add configurable `DPU_BSP` version `4.13.2`, expose
  a normal Redfish `SoftwareInventory` object from both BMC views, and verify it
  alongside the existing tuple.
- Keep every example stack's `BMC_MOCK_IMAGE` reference derived from the
  downstream patch revision. The retained DPF deployment exposed revision 7
  after the authorized firmware patch had advanced to revision 8, so the live
  BMC lacked `DPU_BSP` and DPF failed post-agent validation while decoding the
  404 body as `VersionInfo`. Each example regression must compare all six BMC
  references with `image-reference.sh`; rebuilding the parent container is an
  explicit runtime step when that patch input changes.
- The real kubelet selected the generic default-route NIC and registered DPU 1
  as `10.0.2.15` instead of its unique OOB address `192.168.50.5`. Every DPU VM
  shares that private NAT address, so later nodes would collide and kube-proxy
  derived the wrong node identity. Keep this cluster setup out of the hardware
  shim: the example DPU image now installs a launch-time configurator that
  resolves exactly one global IPv4 address from `oob_net0` and writes
  `--node-ip=<address>` to kubelet's supported defaults file before DPF starts
  kubelet. A focused regression exercises the address discovery and exact
  defaults entry.
- Kube-proxy correctly DNATed tenant service traffic to the DPU-cluster API
  VIP, but the generic QEMU NAT default route caused Linux to select the shared
  source `10.0.2.15` before DNAT. The control-plane VM owns the same address, so
  replies never returned. Persist the tenant `10.96.0.0/12` service route on
  `oob_net0`; this selects each DPU's unique OOB source without changing the
  real DPF service or kube-proxy configuration. The DPF flannel chart exposes
  its CNI JSON but expects the BlueField OS to provide the host conflist, so the
  Ubuntu-based lab DPU image also installs the matching
  `/etc/cni/net.d/10-flannel.conflist` during static image provisioning.
- Ubuntu ships the real `fwctl` kernel module but does not load it before DPF's
  telemetry pod mounts `/sys/class/fwctl`; Kubernetes cannot create a missing
  directory inside sysfs. The example DPU image now loads `fwctl` through
  `/etc/modules-load.d`, creating the genuine kernel class at boot rather than
  faking another filesystem surface.
- The real SR-IOV device plugin ignored the modeled BF3 parent because its PCI
  sysfs identity stopped at `device` and VPD. GHW v0.19.1 reads the PCI
  `modalias` as its authoritative identity and silently discards entries that
  omit it, even when the individual identity files exist. Publish the complete
  BF3 modalias together with vendor, class, subsystem, and driver identity.
  `sriovnet` discovers SFs as child auxiliary directories of that PCI function
  rather than independent entries in `/sys/bus/auxiliary/devices`, so extend
  `mlnx-sf` to create each SF under its PCI parent, link the auxiliary bus entry
  and netdev, and repair those relationships idempotently for an existing SF.
  The real plugin runs in a private sysfs mount, so the example must mount the
  DPU host's `/sys` into that one DPF DaemonSet for the bind-mounted hardware
  model to cross the container boundary. DPF also selects RDMA SFs: back each
  dummy SF netdev with Ubuntu's real `rdma_rxe` kernel transport rather than
  weakening that selector. Model the auxiliary function netdev (`sfN`) and its
  switchdev representor (`pf0sfN`) as the two ends of a real connected veth
  pair: OVS CNI moves the former into the pod namespace and attaches the latter
  to the host bridge. Separate dummy devices satisfy discovery but cannot carry
  traffic between those two endpoints. A retained-DPU test proved that backing
  RXE with the movable function endpoint removes the corresponding uverbs
  device before containerd consumes the real SR-IOV plugin's allocation
  response: all 26 allocated nodes disappeared while the four unallocated nodes
  remained, despite self bind-mounting each path. Back RXE with the stable
  `pf0sfN` representor instead; OVS attaches that side to the host bridge
  without moving it into the pod namespace. Keep the uverbs bind mount as a
  secondary lifetime guard, without changing DPF or replacing its device
  plugin. Focused regressions verify pair
  creation, allocated-endpoint idempotence, rejection of legacy disconnected
  dummies, the exact modeled files and links, kernel-module provisioning, and
  the consumer mount; continue using the real SR-IOV plugin rather than adding
  a second fake device plugin.
- DPF DHCP correctly supplied the OOB address, gateway, DNS, and NTP options,
  but the DPU had no route from OOB to NICo's admin service subnet. A host route
  alone was insufficient because the DHCP relay's declared `.1` admin/OOB
  gateway had IPv4 forwarding disabled. A retained-deployment experiment
  proved the intended path end to end: enable forwarding in the existing Go
  relay, grant only `NET_ADMIN` in addition to its DHCP capabilities, and
  persist the runtime site admin prefix through the DHCP-advertised OOB gateway
  in the DPU networkd configuration. The real DPU agent then reached the real
  NICo API at `carbide-api.forge:443`; no example process calls another
  example process, and no NICo or DPF source is patched.
- Flannel's default interface selection is invalid for this virtual topology:
  every DPU's QEMU egress interface has `10.0.2.15`, so all tenant nodes
  advertised the same overlay endpoint. Nodes hosting a local CoreDNS replica
  masked the fault, while a rebooted third node could not reach DNS across the
  overlay. Configure the real rendered flannel DaemonSet with
  `--iface=oob_net0` and disable self-heal on its owning Argo CD Application
  before the example-owned patch, so each node advertises its unique OOB IP.
- The containerized DPF agent cannot perform insecure discovery without its
  per-machine interface ID, and merely placing Scout-issued certificates in
  `/opt/forge` does not provide that identity. A retained DPU validated the
  production bootstrap path first: fetch the interface UUID from NICo's OOB
  PXE user-data endpoint, use the host-facing PF/factory MAC reported through
  Redfish (not the DPU OS OOB MAC), and run the real Scout against the external
  NICo API on port 443. The example DPU image now performs that one-shot Scout
  bootstrap after its OOB route and hardware shim are ready. The separate
  question of how the DPF-managed containerized agent consumes the per-node
  config remains under live validation; do not patch the NICo chart or claim
  that certificate issuance alone solves agent discovery.
- The stock dual-port HBN template emits DPF's explicit
  `invalid-network`/`invalid-namespace` placeholder and also renders `p1_if`
  and `pf1hpf_if`, even though the lab's single-port BlueField model exposes
  only physical `p0`. Multus correctly rejects the placeholder, and HBN's OVS
  watcher fails on the nonexistent `p1` port with `ofport=-1`. Filter the exact
  placeholder and only those two second-port interfaces from the HBN network
  annotation and startup config, reduce the requested SF count to match, and
  remove a stale `p1` OVS port before the watcher starts. Retain every other
  real DPF-generated attachment; do not add a fake second port merely to
  satisfy the template.
- `guest-dpu-kubectl.sh` executes kubectl inside the control-plane VM, so host
  paths passed through `--from-file` do not exist at the command boundary.
  Read the example-owned HBN supervisor transformer on the Spark host and pass
  its contents through `--from-literal`; keep a focused regression that rejects
  the broken host-path form.
- Once the agent loaded that per-node config, its firmware report exposed the
  next false identity: `flint` derived Base MAC from the DPU chassis serial and
  therefore reported the OOB NIC (`...:03`) instead of the host-facing PF
  factory MAC (`...:02`). Supplying the PF MAC to the existing firmware query
  made real NICo discovery succeed. Persist this value in the modeled MST
  device during hardware initialization and make the strict Go `flint` shim
  read only that device state; do not infer firmware identity from DMI or add a
  NICo exception.
- The retained DPF service set exposed two generated-pod compatibility issues.
  HBN was given `hostPID: true` while debugging its host-network-namespace
  initialization; an extra `/proc` mount was tried and not retained. The claim
  that PID 1 namespace entry inherently requires `hostPID` was not established
  and is corrected by investigation 3 below. DPF also renders SF OVS attachments
  as `dpdk`, but the lab's
  hardware shim intentionally backs representors with real Linux netdevs.
  Selecting OVS `system` ports made HBN initialize, program valid ofports, and
  become 2/2 Running. The example's first-pass setup patches only these
  generated consumer resources, plus the agent's host machine-config mount and
  global `--config-path` argument. A durable operator/chart input for these
  per-node and virtual-hardware settings remains preferable; do not convert
  this into a NICo/DPF source patch without explicit authorization.
- Argo CD self-heal restored the generated HBN annotation, NICo DPU-agent
  arguments, and Multus `interface_type` after the DPF controllers reconciled,
  undoing working example post-render changes. Disabling self-heal was an
  initial debugging workaround, not durable ownership: DPF can restore the
  Application itself. That approach is superseded by the site-configuration
  decision below. Removing the remaining generated-resource mutations is
  unfinished work; never disable controllers to preserve them.
- The agent's LLDP sidecar originally could not start because kubelet projected
  its unused service-account token below `/var/run/secrets` while the chart
  also mounted the host's `/run` read-only. Disabling token automount for this
  pod allowed both containers to run. The sidecar then correctly reported that
  the Ubuntu DPU image lacked the standard `lldpcli`; installing the real
  `lldpd` package cleared the warning. Keep this as static base-OS packaging,
  not an `lldpcli` shim.
- The DPU inherited QEMU's `10.0.2.3` resolver from the library runtime NIC in
  addition to the lab Unbound VIP. Kamaji's generated CoreDNS load-balanced
  between both upstreams, so AAAA queries for the private `.forge` zone
  intermittently received a public-root `NXDOMAIN` and the real DPU agent
  rejected the entire lookup. A retained-deployment test proved the supported
  node-level fix: preserve DHCP and egress on the runtime NIC but set
  `UseDNS=false`, leaving the lab Unbound VIP as CoreDNS's sole upstream. Keep
  the NICo API URL absolute with a trailing dot so the agent does not append
  `cluster.local`; do not patch Kamaji's reconciled CoreDNS ConfigMap.
- HBN's `hostPID: true` workaround changes python-daemon's parent-PID test:
  `nvued --daemon` detaches because Supervisor is no longer PID 1. Supervisor
  retries, leaving multiple NVUE processes using the same configuration store.
  The retained pod had three instances and reported store corruption. Backed
  up its state under `/var/log/hbn/nvued-recovery.2xsmI0`, stopped those exact
  processes, and removed `--daemon` from the Supervisor command. One foreground
  instance now answers `/nvue_v1/system` through its Unix socket. The
  example's generated-DaemonSet setup now prepares and mounts an idempotently
  corrected Supervisor configuration with that same helper. After the modeled
  SF endpoints were connected, real `nl2doca` created its ACL resync control
  and stayed running; the DPU agent then applied NVUE revision 5 and reported a
  concrete managed-network version. NVUE's applied configuration preserves
  `system.api.listening-address=0.0.0.0`; the retained corrupted-store recovery
  required one nginx listener repair, so a clean-image E2E must still prove
  that no recovery-only listener step is needed.
- Ubuntu's ordinary Open vSwitch 3.7 schema does not expose DOCA's
  `doca_initialized` field. The real SFC controller therefore crashed before
  any example dataplane behavior could be tested, and `nl2doca` rejected the
  non-DOCA OpenFlow surface. Installing NVIDIA's arm64 Ubuntu 26.04 DOCA 3.4.0
  Open vSwitch packages made the unchanged OVS CNI and SFC pods healthy and
  allowed `nl2doca` to remain running. Keep this as static DPU-OS packaging:
  `dpu/install-doca-openvswitch.sh` downloads exact versioned packages with
  pinned SHA-256 values, retries transient repository transport failures, and
  verifies the installed versions. It is a real platform dependency, not an
  OVS shim or a NICo/DPF source patch.
- The retained deployment was created from a cached `nico-local-dpf/dpu-os`
  parent that predated both the DOCA Open vSwitch and `lldpd` packaging. After
  the DPU reinstall, all three nodes therefore reverted to Ubuntu OVS 3.7.1;
  real `nl2docad` repeatedly received `OFPBMC_BAD_FIELD` for DOCA's
  `tun_eth_dst` action and never created `/cumulus/nl2docad/ctrl/acl/resync`.
  Installing the already-pinned DOCA packages live and restarting only OVS
  made all three running `nl2docad` processes initialize and create the ACL
  endpoint; the unmodified DPU agent then applied revision 15 and reported its
  managed network version. This is another direct instance of the parent-image
  cache rule above: a clean validation must explicitly rebuild the changed DPU
  OS parent before descendants.
- Installing the real `lldpd` package noninteractively can still stop at a
  conffile prompt when the DPU base already supplies `/etc/default/lldpd`.
  Preserve the existing platform configuration explicitly with dpkg's
  `--force-confold` policy for both package-install phases. A focused example
  regression requires that policy; do not replace `lldpcli` with a shim.
- A reboot of the oldest retained DPU exposed two persistence edges. Its
  long-lived DPF-agent certificate and kubelet configuration were absent, so
  the real agent fell back to a bootstrap token that had expired at `23:14Z`
  and correctly received `Unauthorized`. The newer DPU 2/3 instances retain
  their agent certificate and run kubelet while the service remains disabled,
  confirming that DPF owns kubelet lifecycle; do not enable it in the image.
  Separately, the modeled SF inventory is stored under
  `/var/lib/nico-local/hardware`, but `hardware-init` incorrectly replaced it
  with an empty list on every boot. Preserve that inventory, then use
  `mlnx-sf --restore` from `nico-local-hardware-init.service` to replay its
  boot-scoped veth, RDMA, and sysfs realization. It must not synthesize
  unrequested SFs or depend on another example service. A clean-run reboot
  acceptance check must confirm long-lived DPF-agent state survives before
  declaring the older DPU's missing certificate a general image bug.
- Linux can return `EINVAL` when reading the standard `carrier` sysfs file for
  a down netdev. The example hardware initializer must treat only that
  attribute/error pair as temporarily unavailable while continuing to reject
  missing or invalid required identity attributes. A focused Go regression
  covers the optional carrier read and preserves strict handling elsewhere.
- The example hardware initializer's sysfs bind mounts must be restart-safe.
  A retained-image repair replaced the initializer binary while its original
  one-shot service still owned the mounts; restarting it removed the mounted
  `p0` source and left a `//deleted` bind mount, then failed with `ENOENT`.
  Detach only the four example-owned sysfs targets before rebuilding them,
  tolerate the normal first-start not-mounted result, and preserve every other
  unmount error. Focused Go regressions cover the cleanup order and failure.
- `nico-pxe` serves the launch-time site root from its pod-local boot-artifact
  volume. DPF finalization rolls that pod after publishing the mutable DPU
  artifact, which removes an earlier one-shot copy and makes Scout receive 404
  for `/public/blobs/internal/site-root.pem`. After the control plane and REST
  endpoint are ready, the example preparation workflow must republish the
  current rotated site root into the final PXE pod before enrollment begins.
  The Scout lifecycle regression enforces that this publication occurs after
  `vm stack up`; no NICo or DPF source patch is involved.
- Apply the virtual-hardware `DPUFlavor` adaptation before any DPU is enrolled.
  Both `DPUFlavor.spec` and each DPU's `spec.dpuFlavor` reference are immutable;
  after enrollment, DPF's `OnDelete` update strategy can migrate an existing
  DPU only by deleting and recreating its DPU object. The retained deployment
  must therefore finish its already-recorded reboot sequence in place, while a
  clean run must prove every DPU is born referencing the no-GRUB-parameters
  flavor.
- Do not use a DPU cold stop/start as a recovery substitute for DPF's warm
  reboot. The retained virtual firmware selected PXE again on cold start and
  reinstalled the published DPU image, removing all live-staged example fixes.
  The current deployment was repaired by restoring the same validated payload
  from local caches. A clean E2E must verify the one-time DPF/PXE boot override
  is cleared before treating cold-start persistence as working.
- Spark proves that AAVMF chainloads NICo's exact `aarch64/ipxe.efi`, that iPXE
  discovers the virtio-net SNP device, obtains a second DHCP lease, executes
  its embedded script, and calls NICo's boot API. The earlier no-SNP diagnosis
  was incorrect. Do not add a timeout or direct installer fallback around this
  path.
- The DPF-generated DPU-agent DaemonSet originally addressed the HBN pod's
  NVUE endpoint and consumed its generated password. In this lab the real agent
  must instead cross the explicit hardware boundary on each DPU host: run it
  with host networking, address `127.0.0.1:8765`, and align the generated
  password Secret with the fixed non-secret credential baked into the example
  DPU image. The retained deployment validated this path with the unchanged
  agent reporting zero health alerts.
- Real HBN owns an OVS interface named `vxlan0` on `br-hbn`. The hardware shim
  returned 500 while reconciling its independent `br-vpc` because it attempted
  to reuse that globally unique OVS interface name. Namespace example-owned
  tunnels as `nico-vxlan0...`; after deploying that change live, all three
  agents applied their revisions with an empty `write_config_error` while HBN
  remained unmodified.
- NICo intentionally rejects direct DHCP from an assigned DPU-backed host
  because production expects the DPU to proxy that lease. Keep the lab network
  contract separate: the example relay gives only the three declared host
  firmware MACs deterministic admin leases for both firmware and chainloaded
  iPXE. It always serves `aarch64/ipxe.efi` as the ARM NBP; the embedded script
  calls NICo's boot API and NICo alone selects Scout, the standard
  `aarch64/qcow-imager.efi`, or tenant boot. Publish the DPU ConfigCd installer
  separately as `aarch64/dpu-qcow-imager.efi` so it cannot be selected for a
  host by NICo's standard ARM image-based-OS path. Mirror only native-firmware
  DHCP upstream as a NICo discovery observation, discard the competing DHCP
  reply, and let chainloaded iPXE proceed directly to the lifecycle boot API.
  Runtime regression evidence must show the firmware and iPXE leases, the exact
  NBP transfer, and a successful `/api/v0/pxe/boot` request with no installer
  fallback.
- The retained ConfigCd recovery boot exposed that the shared ARM qcow-imager's
  systemd-networkd match listed only the three DPU PXE MACs. The host kernel
  booted and detected both its target disk and read-only ConfigCd, but could not
  reach the HTTP image because Linux never configured its host admin NIC. The
  static PXE parent now includes all three modeled host admin MACs as well as
  the DPU MACs, with an example regression covering the exact bounded set.
- The DHCP relay's Multus network namespace must forward between its admin and
  OOB interfaces. Kubernetes mounts `/proc/sys` read-only for the unprivileged
  relay, while this cluster does not allowlist `net.ipv4.ip_forward` as a pod
  sysctl. Enable forwarding in a privileged one-shot init container scoped to
  that pod network namespace, then run the relay with only its narrow network
  capabilities. Use a `Recreate` Deployment strategy because two relay pods
  cannot simultaneously own the fixed DHCP endpoints and Multus addresses.
- The retained control plane exposed another parent-image cache over-hit: the
  mutable `nico-local-pxe-artifacts` image served the DPU layer but omitted the
  already-built host layer. As with Docker images, rebuilding a child does not
  rebuild a changed parent. A clean run must explicitly rebuild or republish
  the parent artifact image, roll only `nico-pxe`, and verify both
  `/dpu-image` and `/host-image` before enrollment; never infer freshness from
  an unchanged tag.
- A retained host install also exposed a qemu qcow HTTP-block failure: direct
  `qemu-img convert` range requests eventually remained in `CLOSE-WAIT` and
  stopped writing even though the NICo PXE URL remained healthy. The dedicated
  host firmware shim must download the NICo-published qcow2 sequentially,
  validate the registered SHA-256, and run qemu conversion and comparison from
  the local staged file. Before conversion it clears any target tail beyond
  the qcow virtual size so reprovisioning a larger disk cannot fail comparison
  on stale data.
- The earlier `NICO_LOCAL_ARM_HOST_INSTALLER` relay setting was a design error:
  it let a timer select an installer outside NICo's boot API and could send a
  host into the DPU installer. Remove that setting and the timer entirely.
- The retained host exposed a missing virtual-hardware boundary rather than a
  NICo or DPF service bug. Real DHCP, FMDS, HBN, and the SFC controller were
  running, but the QEMU host-facing netdev `host0` lived on the behavioral
  NVUE shim's `br-vpc`; DPF's `pf0hpf` service interface consequently remained
  Pending and host DHCP broadcasts never reached `br-sfc`. A sysfs-only
  `phys_port_name=pf0hpf` model is insufficient because DPF resolves PFs from
  kernel devlink state, which a VM cannot truthfully synthesize. Adapt only
  this virtual hardware boundary by rendering `pf0hpf` as DPF's native patch
  interface from `br-sfc` to the shim-owned `br-vpc`. DPF continues to own its
  bridge and service-chain flows; the shim owns only its peer bridge and sends
  DHCP, ARP, and FMDS link-local traffic through the patch. Do not repair this
  by assigning the tenant address, calling phone-home, or programming
  `br-sfc` behind DPF's controller.
- Once that path was connected, the retained host obtained its real
  `10.123.0.1/31` lease and FMDS returned the assigned instance ID plus NICo's
  generated phone-home cloud-config. The host image still selected the VM's
  empty NoCloud config drive first, so it never consumed FMDS. Install a
  static image-time cloud-init datasource policy of `[ Ec2, None ]` pointing
  at `http://169.254.169.254`; this mirrors a production host consuming its
  DPU metadata service and prevents test-infrastructure CIDATA from masking
  the real instance payload. Keep the phone-home payload generated by NICo;
  do not synthesize it in the example.
- NICo REST's retained default phone-home URL used the obsolete FMDS
  compatibility port 7777 while the deployed real FMDS service listens on its
  current metadata port 80. Set the supported `site.phoneHomeUrl` value in the
  static NICo REST Helm input and keep the generated cloud-init payload owned
  by NICo. The retained host reached the corrected endpoint through the native
  DPF service chain; no example process fabricated a callback.
- The example FMDS image omitted `iproute2`. A live compatibility command made
  BusyBox provide `ip`, but failed to forward the chart's existing arguments,
  launching FMDS without its DPF-generated CA and machine-certificate flags.
  Forwarding the arguments immediately restored the authenticated configuration
  and exposed the underlying packaging bug. Install the real `iproute2`
  dependency in the example-built FMDS runtime image so clean deployments use
  the upstream entrypoint and chart arguments without a command override.
- The installed host retained equal-cost default routes from both its PXE/admin
  NIC and its NICo/DPF-managed tenant NIC. Linux flow hashing sent cloud-init's
  phone-home POST over the admin network even though a separate metadata GET
  happened to select the DPF link. Give only the three statically known modeled
  admin MACs a higher DHCP route metric in the host OS image. The admin path
  remains usable before tenant provisioning, while the DPF-issued route becomes
  the unambiguous default once present.
- A second tenant assignment exposed a split-brain dataplane hidden by the
  behavioral NVUE endpoint: the agent reported the new NICo network versions
  as applied while the real node-local HBN pod retained an older VPC. Host 1
  happened to work only because HBN had received its configuration before the
  agent was redirected. Do not extend that false-success path. Preserve the
  DPF chart's generated HBN Service address and shared credential, whose Service
  already uses `internalTrafficPolicy: Local`, and wait for the real HBN rollout
  after applying the lab's generated-resource adaptations. The shim must not
  replace NVUE, HBN, or the tenant dataplane; this restores Decisions D4 and D9.
### Retained-run finding: SF identity must survive hardware-init restart

- Restarting `nico-local-hardware-init` rebuilds the modeled PCI and auxiliary
  sysfs trees. Persisted SF restore must recreate each auxiliary device and its
  `net/` directory even while CNI has moved the SF endpoint into a pod.
- This is hardware-boundary behavior: a real BlueField keeps the auxiliary SF
  device present while the endpoint changes network namespaces. The example
  must not replace that behavior with Kubernetes resource or HBN workarounds.

### Retained-run decision: the host bridge is hardware wiring, not a dataplane

- Replace the DPF path's resident behavioral NVUE service with an example-owned
  one-shot `host-link` binary. It creates only the transparent `br-vpc` bridge,
  attaches QEMU's real `host0` netdev, and leaves DPF's native patch interface
  to join the bridge when the service interface reconciles.
- The host-link boundary must not create tunnels, allocate tenant addresses,
  serve NVUE, or install policy for DHCP, FMDS, or tenant traffic. Real HBN owns
  those behaviors and the VNI on `br-hbn`.

### Retained-run finding: enable NICo's FNN VPC loopback allocation

- The live site configuration has a valid `vpc-dpu-lo` pool, but omitted
  `fnn.use_vpc_vrf_loopback`. NICo defaults that option to `false`, so the API
  correctly withheld `tenant_vrf_loopback_ip` and the stock DPU-agent template
  could not configure a per-(VPC,DPU) `/32` on the tenant VRF.
- Generate `use_vpc_vrf_loopback = true` in the static site configuration and
  assert it in the example verification. Prove the resulting allocation and
  stock NVUE rendering in the retained deployment before changing a dataplane
  shim. Do not emulate the missing loopback, EVPN route, or VNI in example code.

### Retained-run decision: use the scoped HBN shim for this deliverable

- This decision supersedes the earlier prohibition on a resident HBN/NVUE
  dataplane shim and the later attempt to make the shared VM fabric run the
  complete real HBN EVPN dataplane. NICo and DPF core remain unmodified; the
  upstream DPU agent still consumes NICo's real rendered configuration through
  the production NVUE REST contract.
- The real-HBN investigation validated NICo's local configuration: NICo
  allocated the tenant `/31`, VPC VNI `62051`, DPU VTEP loopbacks, and the
  per-VPC loopback after `fnn.use_vpc_vrf_loopback=true`. Packets entered HBN
  from the host and the generated OpenFlow selected the correct remote VTEP.
- The remaining failures belong to virtual fabric fidelity. Linux OVS's
  `system` datapath rejected HBN's explicit VXLAN push with `EINVAL`. Moving the
  bridges to `netdev` removed that error, but the single shared
  `nico-local-dpf-fabric` broadcast segment exposed multiple link-local routers
  to each unnumbered `p0_if`. HBN expects one underlay peer on that interface,
  so the three DPUs selected non-reciprocal neighbors and never formed a stable
  fabric.
- A production-faithful completion requires a modeled ToR/route-server fabric,
  with a single legitimate peer per DPU uplink and EVPN route exchange. Record
  that as a follow-up TODO; adding that VM and topology is explicitly outside
  the current deliverable.
- For the current example, run `examples/nico-local-dpf/src/nico-hardware-shim`
  as the DPF-mode NVUE/HBN boundary. Keep the real DPU agent, DHCP, FMDS, SFC,
  DPF controllers, and HBN workload deployed. Point only the agent's NVUE
  endpoint at the node-local shim. The shim may implement tenant fabric
  forwarding, but it must derive the VNI and routed `/31` from the agent's real
  NVUE payload and may use only modeled hardware facts such as the host-link
  peer MAC and declared fabric peer IPs.
- Use one multipoint kernel VXLAN netdevice attached to `br-vpc` as an OVS
  `system` port, with a zero-MAC flood FDB entry for every declared fabric
  peer. Linux rejects a second device with the same VNI, local IP, UDP port,
  and underlay interface even when its remote peer differs. Native
  userspace OVS tunnels route through HBN's existing `p0` service-chain port and
  re-enter HBN instead of reaching the modeled wire; kernel VXLAN cleanly uses
  the real QEMU `p0` netdev. All DPU bridges must share the `netdev` datapath in
  this virtual environment so inbound kernel VXLAN packets reach `br-vpc`.
- Preserve the routed semantics: answer ARP for the NICo-rendered local `/31`
  gateway with the modeled DPU host-link MAC, send IP traffic for that gateway
  to DPF's native patch, decrement TTL on decapsulation, and rewrite only the
  destination MAC for the locally assigned host. Do not assign tenant IPs,
  synthesize NICo resources, or infer a VNI from static example data.
- Live validation on Spark proved VNI separation and forwarding: DPU1 and DPU2
  received NICo VNI `62051`, DPU3 retained a different VNI, bidirectional ping
  completed at TTL 63, and HTTP succeeded in both directions between
  `10.123.0.1` and `10.123.0.3`.

### Retained-run finding: tactical controller pauses hide credential expiry

- A retained debugging state had both
  `DPFOperatorConfig.spec.overrides.paused=true` and the real
  `dpuservice-controller-manager` scaled to zero. The latter owns
  `DPUServiceCredentialRequest` reconciliation, so its absence prevented the
  documented 80%-of-lifetime token rotation and left the stock in-cluster
  service-chain controller in `CrashLoopBackOff` after its 24-hour token
  expired.
- Restoring the controller to the single replica declared by
  `DPFOperatorConfig` caused DPF itself to reissue all three credentials; no
  token was fabricated by the example. Deleting and recreating the waiting
  service-chain pod then proved the new token by reaching Ready.
- The finished example must leave the DPF operator unpaused and its service
  controller available. End-to-end verification now rejects a paused operator,
  a scaled-down/unavailable service controller, or expired service credentials.
  Tactical pauses are retained-run debugging actions only and must never be
  encoded in the example.

### Retained-run finding: telemetry requires the fwctl device module

- The stock DOCA telemetry DaemonSet mounts `/sys/class/fwctl`. Loading only
  the `fwctl` core leaves that class absent, so kubelet cannot satisfy the
  chart's `DirectoryOrCreate` host path because sysfs rejects an ordinary
  `mkdir`.
- NVIDIA's documented prerequisite loads both `fwctl` and `mlx5_fwctl`.
  Loading the real `mlx5_fwctl` module in the retained QEMU DPU created the
  standard empty `/sys/class/fwctl` class, allowing the stock pod mount without
  fabricating devices or patching the telemetry workload. Include both modules
  in the DPU image boot list and retain a focused regression for the device
  module.

### Site-configuration ownership: supported defaults first

- The authoritative input for NICo-managed services is the site TOML's
  `[dpf.services.<service>]` section, including chart selection and
  `extra_helm_values`. NICo's SDK applies both DPUServiceTemplate and
  DPUServiceConfiguration; editing those generated objects merely moves the
  same ownership problem up one level. DPF service-configuration values take
  precedence over template values.
- The local image's `library/nico/control-plane/prepare-core-values.py` now
  explicitly declares HBN's public 3.4.0 chart and matching container, 6 GiB
  memory, cached image pull policies, and existing HBN user/Secret references.
  It declares the agent's supported certificate directory and credential
  references through `extra_helm_values`. Keep the existing mounted bootstrap
  CA and topology-derived chart/image registries. Image construction and
  launch-time topology rendering use the same generator.
- These are supported declarative defaults, not a claim that the retained
  E2E deployment is repaired. No replacement charts, CNI adapters, or fake
  success settings were introduced. The user deferred the remaining
  workarounds while asking for this default-site update.
- DPFOperatorConfig has chart-reference hooks at `spec.flannel.helmChart`,
  `spec.multus.helmChart`, and `spec.sriovDevicePlugin.helmChart`, plus the
  OVS CNI image hook at `spec.ovsCNI.cni.image`. Keep stock implementations
  until an actual replacement is selected; do not emit placeholder references.
- DPF 26.4's DPUServiceNAD controller and Multus chart hard-code
  `interface_type: dpdk`. There is no `system` setting in that CRD. The
  installed agent chart does not expose the host-network/config-mount
  adaptations, and HBN does not expose `hostPID`. The agent chart's
  `hbn.nvue_https_address` is a service-name fragment, not a raw endpoint;
  NICo also supplies it in the higher-precedence service configuration.
  Do not claim `extra_helm_values` fixes these limitations.
- NICo derives SF population and startup YAML from its interface inventory;
  preserve that relationship. DPF's `invalid-network` marker is intentionally
  removed from pods by its pod-IPAM injector after preparing CNI arguments.
  The earlier instruction to strip it from generated DaemonSets is superseded.
  Replacing those incorrect waiters and the remaining consumer patches stays
  on the follow-up list.
- Regression coverage renders the actual defaults for amd64 and arm64, parses
  the embedded TOML, checks the supported values and credential references,
  verifies registry inputs are respected, and keeps PXE mode free of DPF
  configuration. The new default assertions failed before the change.
- Rebuild a changed control-plane parent explicitly before its example child;
  child image builds do not rebuild parents from source. No image build,
  cluster deployment, or new E2E run is part of this configuration-only change.

### Three DPF compatibility investigations — decisions pending

The user requested that these three issues be recorded and investigated before
choosing an implementation plan. This is a bounded investigation, not approval
to implement an adapter, replace a chart, patch upstream source, or change the
retained deployment. Record evidence and unresolved questions separately from
candidate solutions. Other known example issues are outside this investigation.

1. **OVS attachment port type.** DPF-generated SF attachments request `dpdk`,
   while the modeled representors are Linux netdevices. Trace the pinned NAD
   generator, installed OVS CNI, SF allocation, and representor lookup before
   deciding where an adaptation belongs. Determine whether the existing CNI
   image configuration hook is sufficient without changing generated objects
   or bypassing allocation. A narrow Go adapter is only a candidate.
2. **NICo agent deployment settings.** The retained workaround adds a per-node
   config mount, `--config-path`, host networking, and a node-local NVUE endpoint.
   Inspect the exact deployed chart and agent bootstrap/configuration paths.
   Separate machine identity, certificate access, and shim connectivity; do not
   assume that all current overrides are necessary. An example-owned chart
   using unchanged upstream binaries is only a candidate, requiring a separate
   decision about scope and ownership.
3. **HBN PID/network namespace behavior.** The retained workaround adds
   `hostPID` and changes Supervisor's NVUE invocation. Trace the exact HBN chart
   and container entry points to explain the namespace requirement and compare
   it with the expected physical deployment. Reassess the requirement under the
   already-approved scoped HBN shim without silently removing real workloads.
   Do not package the workaround before establishing its cause.

Any eventual solution must survive normal NICo, DPF, and Argo reconciliation,
preserve real lifecycle/status ownership, and have regression coverage. No
solution among these candidates has been selected or authorized by this entry.

#### Investigation evidence and limits

Inspected the local example and the retained Spark deployment read-only. The
NICo VM reports source revision `cefabca687c50384d52161eea744349b947fb7ba`;
its agent chart is `nico-dpu-agent:0.1.0`. The deployed OVS CNI image is
`nvcr.io/nvidia/doca/ovs-cni-plugin:v26.4.0`; HBN uses chart `3.4.0` and image
`nvcr.io/nvidia/doca/doca_hbn:3.4.0-doca3.4.0`. Read the installed NICo source,
HBN container scripts, container mount specifications, and live resource state.
No provisioning script, image build, new E2E run, pod restart, or Kubernetes
mutation was performed. Only this plan document was edited.

**1. OVS attachment port type — confirmed incompatibility; adapter not selected.**

- Both the pinned DPF NAD controller and the stock Multus `mybrhbn` template
  generate `interface_type: dpdk`. Fixing only the Multus chart would not change
  the other controller-generated attachments. The NAD controller uses server-side
  apply with force ownership, explaining why editing the child NAD is not a
  durable input.
- On retained DPU1, modeled ports including `pf0sf8`, `pf0sf13`, and `pf0sf20`
  currently have type `dpdk`, `ofport=-1`, and the OVS error `Address family not
  supported by protocol`. The local `mlnx-sf` model implements SF endpoints and
  their representors as connected Linux veth pairs. This is a concrete
  representor-backend mismatch, not evidence that SF allocation should be
  bypassed.
- The supported `DPFOperatorConfig.spec.ovsCNI.cni.image` hook exists, but it
  selects a whole deployment image: the stock init container copies `/ovs`,
  `/ovs-mirror-producer`, and `/ovs-mirror-consumer` into `/opt/cni/bin`, and the
  main container executes `/marker` from the same image. A wrapper image must
  preserve these contracts. A separately packaged delegate binary would not
  automatically be copied onto the node by that init command.
- Installed `/opt/cni/bin/ovs` build metadata identifies the upstream
  `github.com/k8snetworkplumbingwg/ovs-cni/cmd/plugin` module and sriovnet revision
  `24ab680f94f3`, but the inspected metadata did not identify the plugin's exact
  VCS revision. Do not equate today's upstream `main` with the shipped binary.
- Still unresolved before selecting a solution: identify the exact packaged
  CNI implementation/source provenance; establish the smallest adaptation that
  preserves device-ID/representor lookup, allocation, IPAM, CNI results and
  errors, and ADD/CHECK/DEL behavior; determine how the unchanged implementation
  would be delivered alongside any adapter. No CNI invocation that changes
  interfaces was performed during this investigation.

Sources: [DPF NAD generation](https://github.com/NVIDIA/doca-platform/blob/v26.4.0/internal/dpuservicechain/controllers/dpuservicenad_controller.go),
[Multus NAD template](https://github.com/NVIDIA/doca-platform/blob/v26.4.0/deploy/charts/dpu-networking/charts/multus/templates/network-attachment-definition.yaml),
[CNI image configuration](https://github.com/NVIDIA/doca-platform/blob/v26.4.0/api/operator/v1alpha1/componentconfig_types.go),
[CNI installer values](https://github.com/NVIDIA/doca-platform/blob/v26.4.0/deploy/charts/dpu-networking/charts/ovs-cni/values.yaml),
[CNI DaemonSet](https://github.com/NVIDIA/doca-platform/blob/v26.4.0/deploy/charts/dpu-networking/charts/ovs-cni/templates/daemonset.yaml).

**2. NICo agent settings — distinguish discovery mode, certificates, and NVUE.**

- Certificate mounting is already supported: `certsDir=/opt/forge` mounts the
  host credential directory into both agent init and main containers. Mounted
  bootstrap CA selection is also supported. A replacement chart is not needed
  merely to expose those files.
- The agent uses defaults when no `--config-path` is given. The chart creates
  a config file only for its signing-proxy or supplemental-network features;
  neither is a per-node `[machine].interface-id` setting. Do not activate an
  unrelated feature just to obtain the config argument/mount.
- The current example generator and live site configuration both enable
  `allow_insecure_discovery=true`. In the inspected NICo discovery handler,
  that mode requires a caller-supplied machine-interface UUID; the normal path
  identifies the caller from its network address. The example obtains a UUID
  from NICo's PXE user-data response and writes it to `/etc/forge/config.toml`,
  which the post-render agent patch mounts. Thus this requirement is at least
  partly induced by the example's integration-test discovery mode, not an
  inherent requirement for a production DPF agent chart.
- Initial registration explicitly constructs a discovery client without a
  client certificate. Already-issued Scout certificates therefore do not by
  themselves remove the discovery handler's interface-ID requirement.
- The node-local shim endpoint and host networking are a separate concern.
  `127.0.0.1:8765` only addresses the host-resident shim when the agent shares
  the host network namespace. The stock chart instead constructs a Kubernetes
  HBN Service DNS name, and NICo supplies the service-name fragment in the
  higher-precedence service configuration. A raw IP in
  `hbn.nvue_https_address` is not a supported endpoint override.
- `automountServiceAccountToken=false` addresses another part of the existing
  pod workaround: the LLDP sidecar's read-only host `/run` mount conflicts with
  the projected token location. It is not evidence that machine identity
  requires host networking. The prior failure is recorded above; this
  investigation inspected the chart mounts and retained pod settings but did
  not recreate that failure.
- Still unresolved before selecting a solution: establish whether the normal
  DPF network path can preserve an attributable DPU source address for discovery
  in this topology; determine the minimum node-local NVUE access mechanism and
  credential wiring; account for the LLDP mount separately. Changing the
  discovery setting, adding host networking, and replacing the chart are not
  interchangeable fixes and none is selected here.

Sources: [pinned agent values](https://github.com/NVIDIA/infra-controller/blob/cefabca687c50384d52161eea744349b947fb7ba/bluefield/charts/nico-dpu-agent/values.yaml),
[pinned agent pod template](https://github.com/NVIDIA/infra-controller/blob/cefabca687c50384d52161eea744349b947fb7ba/bluefield/charts/nico-dpu-agent/templates/daemonset.yaml),
[discovery handler](https://github.com/NVIDIA/infra-controller/blob/cefabca687c50384d52161eea744349b947fb7ba/crates/api-core/src/handlers/machine_discovery.rs),
[agent startup and registration](https://github.com/NVIDIA/infra-controller/blob/cefabca687c50384d52161eea744349b947fb7ba/crates/agent/src/lib.rs),
[registration client](https://github.com/NVIDIA/infra-controller/blob/cefabca687c50384d52161eea744349b947fb7ba/crates/host-support/src/registration.rs).

**3. HBN namespaces — original necessity claim unproven; side effect confirmed.**

- The public HBN 3.4.0 chart exposes no `hostPID` setting and does not enable
  it. Its init/sidecar containers mount the host root at `/host`. The installed
  `initbootstrap.sh` runs host namespace operations through
  `chroot /host nsenter -t 1 -n ...`, not a bare namespace entry from the
  container filesystem. Retained container metadata confirms `/host` is a
  recursive bind of the host root.
- `nsenter -t 1 -n` resolves its target through `/proc/1/ns/net`. After the
  chroot, the relevant proc filesystem is `/host/proc`. A short read-only DPU1
  probe created a private child PID namespace while retaining the host proc
  view: its shell reported PID 1, and namespace entry still reached the host
  network namespace (`net:[4026531833]`). This disproves the inference that
  private PID numbering alone requires `hostPID`. It does not prove that a
  completely unmodified HBN pod will initialize successfully.
- The Supervisor side effect has a concrete source explanation. The installed
  Supervisor config launches `nvued --daemon`. NVUE uses python-daemon's default
  detach decision, which treats a parent PID of 1 differently. Sharing host PIDs
  changes that parent relationship, explaining the previously observed detach/
  restart/duplicate-process behavior and the foreground-mode workaround.
- Current HBN pods already have `hostPID=true` and the Supervisor workaround;
  their `hbn-init` completed, but `hbn-sidecar` is not Ready and the main HBN
  container is waiting. The contemporaneous invalid `dpdk` representor ports
  belong to issue 1; do not label that state proof of a PID-namespace fault.
- Still unresolved before selecting a solution: recover or reproduce the exact
  original namespace error with the stock chart's mount layout, verify the host
  proc view and required capabilities there, and determine whether the
  hostPID/Supervisor workaround can both be removed. The isolated read-only
  probe is not a full HBN rollout test. Keep the approved scoped HBN shim and
  deployed real workload policy unchanged pending that evidence.

Sources: [public HBN 3.4.0 chart archive](https://helm.ngc.nvidia.com/nvidia/doca/charts/doca-hbn-3.4.0.tgz),
[namespace-target semantics](https://man7.org/linux/man-pages/man1/nsenter.1.html).
Container evidence was read from DPU1's existing HBN image snapshots:
`initbootstrap.sh`, `ovs-watcher.py`, `etc/supervisor/supervisord.conf`,
`usr/sbin/nvued`, and `usr/lib/python3/dist-packages/daemon/daemon.py`.

These findings narrow the three questions; they are not an implementation plan.
The CNI adapter and example-owned chart suggestions remain unselected candidates.

### Authorized focused Go CNI validation — September 9, 2026

The user subsequently authorized the narrow validation plan: local Go tests,
an isolated attachment on one retained DPU, then CNI image packaging and a
DPF/Multus test only after the lifecycle checks pass. This selects the CNI
adapter experiment, not a NICo/DPF source patch or a production rollout despite
failed acceptance gates. No Git operation was authorized or performed.

- Added `examples/nico-local-dpf/src/ovs-cni/`: translate only modeled-SF
  `interface_type: dpdk` requests to `system`, then delegate to the exact
  checksum-pinned installed CNI. Recognition uses the modeled auxiliary bus and
  actual veth representor, not private inventory RPCs or fabricated devices.
  Preserve allocation/device IDs, IPAM, arguments, environment and upstream
  results/errors. Local translation and lifecycle regressions pass, including
  the race detector; the translation test failed with the fix disabled.
- Added the `cni-attachment/` retained-lab runner. A temporary resource-only pod
  reserves one SF through the real device plugin, preventing allocation races.
  No installed CNI replacement, HBN migration, controller suspension, image
  rebuild, core/builder modification, or new E2E deployment occurred.
- Retained DPU1, SF26: stock ADD fails readiness and rolls back its unusable
  DPDK port. Adapted ADD produces a healthy `system` port with the original SF
  endpoint, and bidirectional traffic passes with zero loss. DEL, repeated DEL,
  reattachment/traffic, and missing-device rejection also pass.
- **CHECK gate remains failed.** The exact shipped vendor implementation checks
  all interfaces in OVSDB, not just the requested bridge. It rejects the 29
  pre-existing erroneous interfaces. The adapter must not suppress this error;
  the final focused run exits 1 despite passing the independent traffic and
  lifecycle diagnostics. Image rollout remains gated.
- A separate OVS namespace experiment was unsuitable: moving the representor
  removes its modeled sysfs exposure and RXE transport. Restored only the
  reserved SF's interfaces, bind mount and `rxe26` via the existing hardware
  owner; stopped the test daemons, removed the test namespaces and reservation,
  and archived its test-only abandoned CNI cache. Do not repeat this partial
  isolation technique. Full clean-CHECK acceptance needs a complete isolated
  DPU fixture or separately authorized repair of the retained production ports.
- Exact vendor provenance is now known from the pinned image's `/.version` and
  `/source-code.tar.gz`. The source archive omits module metadata and non-Go
  embedded assets. A trial source-linked build failed; removed its incomplete
  recipe rather than changing upstream code/dependencies. Packaging remains
  unresolved; the stock installer will not copy a separate delegate binary.
- Five focused Spark runs were supervised sequentially. All reservation pods
  were deleted, all test network objects/OVS processes removed, and the
  installed CNI checksum stayed unchanged. The final deleted pod UID remains
  in kubelet's on-disk checkpoint; no checkpoint edit or kubelet restart was
  performed. Check API/runtime state rather than treating that file as a live
  allocation listing.

Full failure history, source/image digests, recovery details, commands and
artifact locations are recorded in
`examples/nico-local-dpf/cni-attachment/README.md`. In particular, retain the
initial fixture's missing `unix:` URL prefix, the incorrect rollback
expectation, the database-wide CHECK failure, the rejected namespace-isolation
experiment, the source-linked build failure, and the unrelated `kubectl exec`
authorization failure. Do not summarize this work as a green E2E or a deployed
CNI image.

### Disposable CNI lifecycle gate — September 9, 2026

The user authorized one disposable DPU test fixture to finish clean CHECK
validation while preserving the retained stack. This follow-up clears the
**direct CNI lifecycle gate only**; it does not deploy an image or fix the
retained stack's unrelated OVS errors.

- Added `cni-attachment/disposable*.sh` and `disposable.yaml` using existing
  stack schema and the matching installed Spark `vm`, cached Ubuntu 26.04
  ARM64 image, KVM, and a private network. No image rebuild, core/builder
  changes, registry-secret access, or Git operations. No DPU enrollment,
  Kubernetes bootstrap, HBN/NVUE launch, or synthetic allocation checkpoint.
- Use the existing example `hardware-init` and `mlnx-sf` Go binaries to model
  one complete SF with real veth/RXE backing inside the VM. Keep its
  representor and sysfs in the same root namespace. Run the exact pinned
  upstream CNI and the same DOCA OVS package as the retained DPU.
- First run stopped before ADD on SF preflight. Its original UP link was
  captured, but address state was not. Reproduced the guard's rejection of a
  normal IPv6-link-local-only SF; allow only that automatic addressing while
  retaining rejection of IPv4 and global IPv6. Added regression and address
  diagnostics. The retry captured a fresh kernel link-local address.
- **Second run passed, exit 0:** stock negative control and rollback; adapted
  ADD/CHECK/traffic/DEL; repeated DEL; second attachment/CHECK/traffic/DEL;
  missing-device rejection. Both directions of ping had zero packet loss.
  Deliberately breaking only the owned OVS port made CHECK fail with that
  port named in its error; restoring `system` made CHECK pass again. No CHECK
  suppression or upstream source modification.
- Regression coverage now includes disposable VM collision refusal, partial
  launch cleanup, transfer/guest/artifact/teardown errors, and machine-identity
  ownership guards. Local tests including the race detector passed. Verified
  the previous address predicate fails the new link-local regression case.
- Runs were sequential with teardown verified between them. Both disposable
  VMs/networks were removed, including after the first failure. Final inspection
  showed exactly the original 13 running lab VMs and no active CNI test.
  Successful Spark artifacts: `/tmp/nico-cni-disposable.NajwDtLS`.
  Durable log: `~/.local/state/codex-tmux/vmctl1-cni-disposable-2.log`.

Remaining gates: self-contained CNI image packaging (the stock chart does not
copy an extra delegate executable), installation and real DPF/Multus
reconciliation, then integration/network E2E. The external-delegate prototype
is validated, not installed. Full provenance, initial fixture failure, and
acceptance evidence are in `examples/nico-local-dpf/cni-attachment/README.md`.

### Self-contained CNI image gate — September 9, 2026

The user asked to execute the next step. **Image packaging and isolated
node-installation validation are now complete.** This supersedes the older
packaging-blocked entries above; actual DPF/Multus rollout remains pending.

- Added a source-linked build mode to the example Go adapter. Its original
  narrow translation calls the exact shipped upstream CNI handlers through
  their original CNI skeleton. No NICo/DPF/CNI-handler source patch, extra
  delegate executable, runtime extraction, chart patch, or readiness bypass.
  The existing external-delegate build remains a diagnostic option.
- The pinned vendor archive was Go-only. After restoring the known protobuf
  embed data, the first stock-source build failed because syscall assembly was
  also missing. Restored four checksum-pinned non-Go files from the exact
  versions in the shipped binary metadata. A scoped common vendor parent fixes
  the previous GOPATH vendor-resolution issue. Hash-verified every archived Go
  file before/after builds; none was changed. No root module/dependency updates,
  direct VCS fetches, or Git commands.
- Added `cni-image/` build scripts, pinned Containerfile, asset checksums, and
  documentation. The image replaces only `/ovs` and adds example source/build
  evidence. Original marker, mirror plugins, source archive, and version file
  are byte-identical to the pinned base. Go linked-mode tests/race checks and
  default-mode regressions pass. No VM image or parent was rebuilt; no image
  was pushed. Temporary local inspection containers were never started and
  were removed.
- Fixed a cross-engine fixture identity issue before comparison: Docker's
  containerd-backed store exposes the manifest ID; Podman uses the config ID.
  Derive and verify the config hash from archive bytes, with regression coverage
  for OCI/classic layouts and tampering. Corrected the current disposable VM's
  metadata without rebuilding the image or restarting the test.
- `vmctl1-cni-packaged-1` **passed, exit 0**, using one disposable Spark VM.
  The stock chart's exact copy command installed its normal three plugins.
  Installed checksums and VERSION compatibility passed. Actual installed
  `/opt/cni/bin/ovs` passed ADD/CHECK/traffic/DEL, reattachment, repeated DEL,
  missing-device rejection, and broken-port CHECK failure/recovery. Both
  directions of traffic had zero packet loss in both attachment cycles.
  An invalid delegate environment path proved the linked binary is standalone.
- Removed the disposable VM/network. Final check: exactly the original 13
  running lab VMs, no disposable network/VM and no active test. Retained-stack
  configuration, installed CNI, and existing erroneous OVS ports were untouched.

Image: `localhost/nico-local-ovs-cni:606f0e671f94ee41`.
Manifest: `sha256:50a15c7f27c40bc9b1489c44f6939d815551aeeb67dee6c2156e01ccb7418014`.
Local image/build artifacts: `/tmp/vmctl1-cni-image.elsUesdj`.
Spark acceptance artifacts: `/tmp/nico-cni-disposable.bJSijTJo`.
Durable logs: `~/.local/state/codex-tmux/vmctl1-cni-linked-build.log`,
`vmctl1-cni-image-build.log`, and `vmctl1-cni-packaged-1.log`.

Remaining: make the immutable image available to the DPU cluster, select it
through the owning `DPFOperatorConfig.spec.ovsCNI.cni.image` configuration, and
validate real DPF/Argo installation plus Multus attachment. Do not patch an
Argo-managed child DaemonSet or claim full networking E2E based on this slice.

### Native HBN networking follow-up — September 9, 2026

The user's current direction is to execute the remaining networking validation
with the **new `src/hbn-ip` discovery adapter, not the legacy NVUE/HBN service
shim**, initially leaving the ToR control plane out of scope. This supersedes
use of the legacy routing shim for this follow-up. Native NVUE, ifupdown2 and FRR must own
network configuration and forwarding; the adapter supplies only modeled
hardware discovery information.

- The remaining gates are real DPF/Multus CNI installation and attachment;
  HBN/DHCP/FMDS/SFC/agent integration; NICo-provisioned cross-host traffic and
  VPC isolation through the DPUs; and recovery after pod recreation and
  controller reconciliation. The packaged CNI fixture and standalone native
  HBN harness do not establish these integration results.
- Correct the earlier claim that the retained lab already had everything
  necessary for all four gates: that answer assumed the legacy routing shim.
  The retained 13-VM lab has shared DPU uplinks. The current native main example
  has separate point-to-point uplinks and a ToR VM, and its documented migration
  requires a coordinated rebuild. Do not apply that provisioning script to the
  retained lab or silently add the ToR control plane.
- Direct point-to-point peering between two native HBN instances was validated
  by the standalone harness. It is a candidate for a no-ToR integration slice,
  not proof of the full three-DPU topology or third-VPC isolation. The earlier
  shared-link unnumbered BGP failure must not be hidden with fabricated routes,
  EVPN state, or disconnected endpoints. Resolve the integration topology before
  changing it. The subsequent two-DPU-first decision below approves that order,
  not a claim that the smaller slice satisfies every integration gate.
- Native NVUE invokes Git in its container-local `/var/lib/nvue/config`
  revision store, including add, commit, log, and forced revision/apply tags.
  The current repository instructions require fresh explicit permission for
  these indirect operations, including an exception for native internal
  unsigned commits if applicable. Historical permission recorded in the HBN
  investigation is not current authorization. No workspace Git or remote
  updates are part of this request.
- Read-only Spark preflight confirmed the installed client matches the daemon,
  exactly the retained 13 VMs, and no active CNI/HBN/E2E test. No deployment,
  image rebuild, Git operation, or new test was performed in this follow-up.

Preserve the retained lab while resolving these gates. Continue to treat images
like Docker images: explicitly rebuild a changed parent before its children;
do not modify core or builder caching behavior to automate that rebuild.

### Execution order approved — September 9, 2026

The user selected **the two-DPU example first, then the FRR node**. The ToR is
therefore deferred to the next stage, not excluded from the overall work.

1. Validate the directly peered two-DPU path with the current `hbn-ip` adapter
   and native HBN/NVUE/FRR. Preserve native ownership of the host `/31` gateways,
   tenant VRFs, BGP-learned routes and VXLAN forwarding. Reuse the isolated
   native-HBN harness for its focused checks; explicitly distinguish its two
   HBN instances in one disposable VM from real DPF/Multus integration across
   two DPU nodes. Do not count a harness rerun as completing that integration.
2. Then add the stock-FRR ToR node and validate point-to-point DPU uplinks,
   underlay reachability, EVPN next-hop preservation, and cross-DPU forwarding.
   Keep the full three-DPU/VPC and reconciliation acceptance gates outstanding
   until exercised. No legacy NVUE routing shim at either stage.

This approves the sequence, not destruction/rebuild of the retained lab.
Native NVUE's internal Git operations still require the explicit scoped
authorization described above before launching its configuration workflow.

### Direct HBN and FRR-node acceptance — September 9, 2026

The user explicitly authorized NVUE's container-local revision-store Git
operations for these runs. No workspace Git, remote updates, signing-key
access, or upstream source patches were performed. That historical permission
does not replace the requirement for current direct authorization on future
operations.

- Built the current `src/hbn-ip` adapter for ARM64 with VCS stamping disabled.
  Binary SHA256: `9c6c901cfc50a231443c1620700cdb02f98ea814a17da152a1dfd5ee4ac4334a`.
- `vmctl1-hbn-current-direct-1` passed the existing direct native-HBN slice:
  two real HBN containers, native BGP/VRFs, bidirectional traffic, per-tenant
  export withdrawal, live counters/MTU, and carrier/BGP/forwarding recovery.
  Spark artifacts: `/tmp/nico-hbn-fidelity.9aj4PcHG`.
- Added `hbn-fidelity/run.sh --tor`: the same two native HBN instances plus a
  separate stock-FRR VM. Independent addressless L2 wires attach the modeled
  SFs to their VM uplinks; there is no direct connection between the two HBNs
  in this mode. No synthetic routes, peer FDBs, BGP state, or tenant routing
  in the guest's root namespace. The third ToR port is deliberately unpeered.
- Added bidirectional HTTP response-identity checks and full 1500-byte IPv4
  packets with fragmentation prohibited. Tenant-specific response bodies
  distinguish overlapping IP spaces. The surviving tenant must retain HTTP
  when the other's EVPN export is withdrawn. HTTP fixture processes are owned
  and cleaned up. The fault check preserves the healthy DPU's independent ToR
  session and allows native BGP hold-time expiry rather than changing timers.
- `vmctl1-hbn-current-tor-1` passed, including the HTTP/full-packet tests before
  and after failure recovery. Native ToR checks confirmed two established
  IPv4/EVPN peers, BGP-learned VTEP routes, unchanged EVPN next hops, and no
  tenant VRF/VXLAN termination on the ToR. Spark artifacts:
  `/tmp/nico-hbn-fidelity.3fB0ChTH`.
- The ToR run used the earlier example-only fabric image
  `sha256:f07713773b55dfd611f435024d4ffe3c8f15fca79ecbe69171a4b272d4a7a90a`.
  Its build command reused a matching cached artifact. It did NOT yet test
  the subsequent library-parent refactor below.
- Both runs were sequential and supervised through tmux-dispatch. Their VMs
  and networks were removed and absence verified before the next VM workflow;
  exactly the retained 13 VMs remained. Durable logs are in
  `~/.local/state/codex-tmux/`, named after each run above.
- Local discovery, configuration, HTTP identity, ToR observation and lifecycle
  regressions pass. Collision/cleanup tests cover both VM names, all three
  networks, partial launch/transfer failures and fabric-verifier failure.

These are focused native-HBN tests, not a two-node DPF cluster. Real
DPF/Multus CNI rollout, NICo-rendered configuration, service-chain integration,
NICo-provisioned tenant hosts, three-DPU/VPC isolation, ACL enforcement and
controller reconciliation remain unproven by these slices.

### ToR library ownership — September 9, 2026

The user directed that the ToR be a reusable library image with FRR
preinstalled. Implemented `library/tor-arm64` and `library/tor-amd64`, each a
direct child of its matching Ubuntu root. Shared package installation, generic
FRR configuration and persistent kernel forwarding settings live under
`library/network/tor/`; architecture recipes declare those shared inputs.
The images contain no NICo ASN, neighbors, interface names, addresses or tenant
configuration. Catalog-owned boot/service acceptance cases accompany both.

The NICo example's `fabric/` image now derives from the matching ToR library
image and supplies only its site BGP configuration and MAC-based uplink setup.
`prepare.sh` explicitly builds the root, ToR library parent, then fabric child
in that order. No core, builder implementation, or cache-semantics changes.
Parent changes still require an explicit parent build before building a child.

The ARM64 library build completed on Spark:
`sha256:a89588a40eb4b68b6917ddf942a5782715261217bad80053dab7d999385bd128`.
`vmctl1-tor-library-check-1` passed the catalog's ARM64 boot/service checks,
then repeated them after VM stop/start. Verified stock FRR 10.5.1, bgpd,
persistent forwarding settings, a two-layer image, and absence of site BGP
configuration or the NICo fabric service. Removed the test VM.

Explicitly built the example child against that parent:
`sha256:7ecaeeaafd48d46c32392cb091063c89a08a73b05a850bc86d178d16f40317fe`.
`vmctl1-tor-library-child-check-1` passed boot and VM stop/start checks for the
three-layer chain, site ASN/IPv4/EVPN neighbor configuration, preserved EVPN
next-hop policy, inherited forwarding and three 9216-byte uplinks. Removed its
VM and three private networks. That boot check had no HBN peers attached; do
not transfer the earlier networking success to this new image chain without
noting which image was tested. AMD64 VM acceptance has not been run on Spark
(an ARM64 host); never substitute TCG for native KVM.

Build/acceptance logs are preserved under `~/.local/state/codex-tmux/` with
the session names above and `vmctl1-tor-library-build-1` /
`vmctl1-tor-library-child-build-1`. Focused boot drivers and exact temporary
stack files remain in `/tmp/vmctl1-hbn-current.PTVBEOV5` on Spark and
`/tmp/vmctl1-hbn-current.Ja5vZQNQ` locally. The generic acceptance test is
checked in under each architecture's `tests/boots/`. Updated the library
catalog/docs and example parent-first build sequence; no core/builder/CI
implementation changes, commits, pushes or registry publication.
Final Spark inspection confirmed exactly the original 13 VMs, all running,
no owned test VM/network, and no active HBN/ToR test or image build. All owned
tmux sessions were cleaned after inspecting their successful exit statuses;
their durable logs remain available.

### Real DPF integration preflight — September 9, 2026

The user requested completion of the real test. The acceptance target is
DPF-managed HBN with the current hardware-discovery adapter, actual
operator-installed CNI/Multus attachment, NICo-enrolled tenant hosts, and
cross-DPU traffic. Standalone HBN/CNI fixtures do not satisfy this target.

Read-only inspection of the retained Spark deployment found:

- The installed `vm` matches the running daemon. The original 13 VMs remain;
  no new test or image build was started.
- All three Kubernetes DPU nodes report Ready, but all advertise the same
  `10.0.2.15` InternalIP. The example already contains the OOB-address kubelet
  setup in `dpu/configure-kubelet-node-ip.sh`; verify its execution and unique
  node addresses in the new deployment rather than treating Ready as sufficient.
- All three HBN pods are in `Init:CrashLoopBackOff`. On DPU 1, `hbn-init` and
  `nico-local-hbn-supervisor` completed, while `hbn-sidecar` exited 1. Its latest
  retained log ends with `ovs-ofctl add-flow br-hbn` using
  `table=0,priority=0,in_port=-1,actions=54103`. This identifies the failing
  stage and invalid port value, not yet the complete root cause. `crictl` is
  not in the guest's sudo PATH; the evidence came from `/var/log/pods`.
- The owning `DPFOperatorConfig` has no `spec.ovsCNI` override. The packaged
  linked CNI image has not been selected or tested through this real cluster.
  Persist its immutable, cluster-reachable image reference through that owner,
  not a child DaemonSet, before claiming deployment acceptance.
- The retained control plane has `/usr/share/nico/forge-scout` and reports
  source revision `cefabca687c50384d52161eea744349b947fb7ba`, matching the
  example's current pin. This is a candidate for verified artifact reuse;
  the default `prepare.sh` still invokes source Git operations and must not
  be run without their current explicit authorization. No reuse path was
  implemented or executed during this preflight.

The supported checked-in native topology has three separate DPU-to-ToR
uplinks and a ToR VM (14 VMs total). The retained lab has shared uplinks and
no ToR; `check-native-stack.sh` deliberately rejects it. Replacing that
protected deployment requires coordinated user approval. Native NVUE also
requires current authorization for its container-local revision-store Git
operations, including its native unsigned commits; prior fixture-run
authorization does not carry forward. No deployment changes, Git operations,
or new E2E runs were performed in this preflight.

After resolving those gates, wire the CNI image through its owner, explicitly
build changed image parents before children, and run the complete enrollment
and provisioning path. Require unique routable DPU node addresses, healthy
DPF-managed services, genuine Multus attachment, bidirectional tenant HTTP
and full-size packets through the DPUs, and recovery after pod recreation
and controller reconciliation. Record third-VPC isolation separately from
ACL enforcement; do not claim either based on the earlier isolated fixtures.

### Authorized real integration execution — September 9, 2026

The user explicitly authorized replacing the retained 13-VM lab with the
native 14-VM topology and native NVUE's container-local add/unsigned commit/
log/forced revision tags. This does not authorize workspace Git, remote Git
updates, or pinned-source checkout operations. The indirect BMC build issue
discovered below must be resolved before retrying. Keep this authorization
with the ongoing execution across
compaction; do not mistake the previous preflight gate for an unresolved ask.

Execution workspace on Spark:
`/home/devtech1/nico/vmctl1-real-dpf.moqZzfry`.
Local driver/evidence workspace: `/tmp/vmctl1-real-dpf.jm8s2wKc`.
Source copied without Git metadata, caches or built image artifacts. The
retained Scout was extracted before teardown: pinned revision
`cefabca687c50384d52161eea744349b947fb7ba`, executable SHA256
`73fa041dd59f644ec132db0fcbddc6dd697432d477fd6cc462677de81882790f`.
The scoped `build-examples.sh` driver reuses existing NICo/DPU/BMC/Ubuntu
library artifacts, compiles example binaries with VCS stamping disabled,
explicitly force-builds changed DPU OS and host OS parents, then exports them
and rebuilds their control-plane child. No core/builder/cache changes.

Supervised session `vmctl1-real-dpf-build-1` is active; durable log under
`~/.local/state/codex-tmux/`. DPU OS build passed with SHA256
`79e0b6920843b4cc7421b8ed3a59a752245099b9d211a2e0543b7e68a13acb72`;
host OS passed with SHA256
`1b980a01b229cc049c4e466b503ce3c3995f7ee78bc5e8e70d18b2d3b4c79add`.
The ToR parent and site child reused the previously validated matching
artifacts. The control-plane child build is in progress. The old lab has not
yet been removed at this checkpoint; no new E2E deployment has started.

Example integration implementation now publishes the validated packaged CNI
only to the control-plane's local registry, verifies its config digest and
selects a digest reference through `DPFOperatorConfig.spec.ovsCNI.cni.image`.
DPF's rendered NADs remain unchanged and Multus self-heal remains enabled.
The verifier rejects duplicate/QEMU-NAT node addresses and requires the
selected CNI DaemonSet fully updated and Ready on all three DPUs. These are
new source changes under validation, not a claim of live success.

Local CNI identity/owner selection, native HBN/node-address, DPF lifecycle and
host-platform checks pass in `vmctl1-real-dpf-local-check-2`. The initial
local check failed on an obsolete assertion requiring Multus self-heal to
be disabled; changed that assertion to reject disabling it. The failed
session was inspected and cleaned before the successful rerun. Publication,
actual DPF/Multus rollout and tenant traffic remain to be exercised live.

All example-focused `tests/*/test.sh` scripts subsequently passed in
`vmctl1-real-dpf-regressions-1`, including the new registry publication
identity tests (single manifest, ARM64 index, wrong config and transport
failure). The completed session was inspected and cleaned; its log remains.
Additional retained-DPU evidence: the modeled `pf0sf*` ports and absent `p1`
have type `dpdk`, ofport `-1`, and OVS errors reporting
`Address family not supported by protocol`. This supports testing the CNI's
hardware-boundary type adaptation; it is not proof that every HBN init issue
will disappear. `/etc/default/kubelet` in the retained guest contains an
empty `KUBELET_EXTRA_ARGS`; check launch-time address setup on fresh nodes.

`replace-and-run.sh` is prepared in the execution workspace but not launched
at this checkpoint. It uses the retained stack's exact YAML for removal,
verifies no old `nico-local-dpf-*` machine remains, then launches the native
topology and runs CNI publication/selection, enrollment, provisioning and
tenant verification. No second test may start while this runner is active.

### Control-plane build stopped at a Git permission boundary

The control-plane child build unconditionally rebuilds the authorized BMC
mock from its pinned source archive. Preflight missed two indirect Git paths:
Docker Buildx's automatic metadata probe, and Cargo's Git-sourced workspace
dependencies. The build had entered the Docker build before this was noticed;
Buildx may already have attempted `git rev-parse --is-inside-work-tree` in
the archive directory. There is no process audit proving that probe did or
did not run, so do not claim that absolutely no Git invocation occurred.
No workspace Git or remote Git update was invoked intentionally.

Sent SIGINT to the exact owned `vm image build` client (PID 474908).
`vmctl1-real-dpf-build-1` exited 1 with cancellation and Packer termination;
verified no owned Packer/builder VM process remains, then cleaned the tmux
session. Its log is retained. The old 13 VMs are still running and no new
E2E deployment was started. The completed DPU/host artifacts remain reusable.

Updated only the shared lab **image recipe's command environment** to disable
Buildx Git information/labels/dirty checks and Go VCS stamping on both guest
provisioning stages. This is not a vmctl image-builder/core change. The
regression checks require those settings at the sudo guest boundary, where
outer-shell settings alone do not propagate. CNI image regressions pass.
Reference for the optional metadata probe:
https://github.com/docker/buildx/blob/master/build/git.go

Cargo's existing upstream Dockerfile explicitly enables CLI Git fetches.
The pinned source's Cargo.lock contains these Git repositories/revisions:

- `https://github.com/kube-rs/kopium`, detached revision
  `f2e69f0cbae446123ce11ac3a192d9940a56d434`.
- `https://github.com/NVIDIA/libredfish.git`, tag `v0.47.1`, resolved revision
  `6cff6843cd09dfee5b066ea6f16c2b9c69ca5953`.
- `https://github.com/dsx-ai-factory/nv-rms-client.git`, tag `v0.10.1`, resolved
  revision `4bbd502d3d9822fb1dcb8d205b7edaecabb497a6`.

Before retrying, obtain explicit permission for Cargo-managed initialization,
configuration, fetch, detached checkout and revision reads in its disposable
`/cargo-home` build cache for those pins; no user-worktree or remote writes.
Do not patch upstream Cargo sources/dependencies to evade this boundary.
`build-control-plane.sh` resumes only the remaining control-plane/stack-image
builds, without repeating successful DPU/host rebuilds. It is prepared locally
and on Spark but must not run before that permission is resolved. Continue
to supervise the resulting build and verify it has stopped before launching
the prepared replacement runner.

### Standing internal-Git authorization — September 9, 2026

The user's latest direct message explicitly authorizes **all tools that use
Git internally for the rest of this session**. This resolves the preceding
Cargo/NVUE gate and supersedes the earlier per-turn permission restriction
for genuine tool-internal operations in this session. Do not ask repeatedly
for Cargo, NVUE or other normal build/runtime internal Git operations. This
is not permission to execute direct workspace Git commands, commit or push
our work, or manufacture a wrapper to evade those restrictions. Source-patch
and architecture boundaries are unchanged. Preserve this standing
authorization across compaction and subsequent status messages.

Resuming the control-plane child build with the existing DPU/host exports;
the old stack remains intact until that build succeeds. Continue with the
already-authorized 13-to-14-VM replacement and the real DPF/Multus test after
verifying the prior build/test processes are stopped.

The resumed build is supervised as `vmctl1-real-dpf-build-2`; it only rebuilds
the control-plane child and remaining stack host/BMC images. Successful DPU
and host OS exports are reused. Initial tenant traffic and recovery under
controller reconciliation remain separate acceptance gates.

Read the shipped `doca-hbn` 3.4.0 Helm chart during this build. Its supported
values include `additionalInitContainers` and separate init/sidecar/main
image settings. They do not include arbitrary main-container mounts or
`hostPID`; DPUService's `serviceDaemonSet` also does not expose those fields.
The existing provisioning script still patches these child pod settings and
disables self-heal for some applications. These are known durability risks,
not an approved final reconciliation solution. Validate the fresh deployment,
identify the actual required hardware adaptations, and move each supported
setting to its owner before claiming recovery. Do not silently introduce a
new source patch or controller to compensate for an unsupported chart field.
Also inspect the actual installed CNI checksums and Multus-created interfaces;
a Ready installer DaemonSet alone is not proof of an attachment using it.

Additional retained-DPU evidence before replacement: DPU 1 does **not** have
`/usr/local/libexec/nico-local-configure-kubelet-node-ip` at all, and its
`/etc/default/kubelet` timestamp is August 20. Thus its empty defaults are not
evidence that DPF overwrote the new helper's output: this old guest never had
that helper installed. Fresh-image execution and post-enrollment retention
still need verification. The old guest also lacks `rg`; use `grep` there.

During build supervision, found a verifier gap: its four NICo service checks
counted scheduled nodes without requiring healthy pods. Updated the example
verifier to require Running, Ready, non-terminating pods with every declared
container Ready on three distinct nodes. Added positive/negative regressions
for Pending, unready, missing container status, terminating, duplicate-node,
wrong-image and missing-sidecar cases. Synced these host-side verification
files to the execution checkout; they do not require any image rebuild.

Found a second integration configuration conflict while waiting for PXE
assembly: `configure-static-dpf.sh` still selected `system` bridges, removed
the default `netdev` datapath and set the uplink MTU to 1500. The current
host-link hardware setup selects `netdev` and the native topology requires
9216-byte uplinks. Firmware-media prepends VM first-boot commands ahead of
DPF commands, so the old flavor can undo that setup. The retained guest has
netdev bridges, but it was previously modified; that is not fresh-boot proof.

Added a regression requiring both bridges/default datapath to use `netdev`
and p0 MTU 9216; it failed against the old script (exit 1) and passed with the
first-pass lab configuration correction. No upstream NICo/DPF/OVS source is
changed. The active build already consumed its old flavor script. The scoped
replacement driver now requires zero DPU objects and applies the corrected
immutable flavor through the existing configuration script before enrollment.
Do not represent this as an untouched image-only E2E run: validate the live
result, retain the source fix if confirmed, and manually rebuild this changed
control-plane child for a later clean-image acceptance run. No completed DPU
or host parent needs rebuilding for this configuration-only change.

`vmctl1-real-dpf-build-2` completed with exit 0. The control-plane child is
`sha256:3fad7cd2e35f033ace6c55d651b461cee766c7dac9ddc32efa6141ec01ff2bd4`.
NICo/PXE readiness, publication of the built OS payloads, and DPF BFB readiness
passed during construction. The BFB is
`bf-bundle-112e3b8084ba638e09bc04ac6965090445887d479f0e006dbfc6e4fba3b33ca8`.
The build driver also completed both stack host/BMC image builds. Inspected
its successful log, verified the driver and Packer/builder VM processes were
gone, and cleaned the tmux session; its log remains. The readiness and flavor
regression sessions both passed and were also inspected/cleaned.

Revalidated Spark's installed client/daemon match and exactly the original
13 running VMs. Started the authorized replacement as the sole E2E runner
`vmctl1-real-dpf-e2e-1`, durable log under `~/.local/state/codex-tmux/`.
It verifies zero old VMs before starting the new 14-VM native topology, and
retains that deployment if a subsequent runtime check fails. Do not start
another run while it is active. Real Multus/DPF/tenant traffic and recovery
are still pending at this checkpoint.

The original 13 VMs and their stack networks were removed, verified absent,
and replaced with all 14 native-topology VMs. The new control plane completed
first boot and runtime API/REST/PXE/DHCP/BMC rollouts. Brief registry timeouts
and API refusal during certificate refresh recovered without manual changes.
CNI publication and DPFOperatorConfig owner selection succeeded with digest
`50a15c7f27c40bc9b1489c44f6939d815551aeeb67dee6c2156e01ccb7418014`.

`vmctl1-real-dpf-e2e-1` then exited 1 **before enrollment**: flavor replacement
was denied by DPF's admission webhook because DPUSet
`nico-deployment-v2-default` references it. The zero-DPU guard was insufficient;
there can already be a referring DPUSet with no DPUs. The flavor was not
deleted. Inspected and cleaned the stopped runner and verified no overlapping
runner remained. All 14 VMs are retained; never rerun the destructive
`replace-and-run.sh` to resume this deployment.

Read the live CRDs and the pinned upstream DPUDeployment reconciler. The owner
supports changing its flavor reference and propagates that to existing
DPUSets; an empty `dpuSets` array is invalid (minimum one). Running scoped
`adjust-live-flavor.sh` as `vmctl1-real-dpf-flavor-live-1`: with zero DPUs,
create a complete corrected temporary flavor, select it through DPUDeployment,
wait for the DPUSet reference to change, replace the unreferenced original,
restore the original owner reference, then remove the temporary flavor. No
controller pause, finalizer removal, or upstream source patch. This is an
in-place validation operation; check its actual outcome before resuming
enrollment. Upstream owner behavior reference:
https://github.com/NVIDIA/doca-platform/blob/v26.4.0/internal/dpuservice/controllers/dpudeployment_controller.go

`vmctl1-real-dpf-flavor-live-1` passed with exit 0. The original flavor was
replaced only after its owner and DPUSet selected the complete corrected
temporary flavor; both were switched back, and the temporary flavor was
deleted. The DPU service controller remained enabled and passed rollout;
there were zero DPUs throughout. Inspected/cleaned that session. Preserve this
owner-aware procedure in the build-time configuration workflow before clean
image acceptance; the old zero-DPU-only replacement guard is not sufficient
if a referring DPUSet already exists.

Started `vmctl1-real-dpf-e2e-resume-1` with `resume-e2e.sh`, using the retained
14 VMs and the same exclusive E2E lock. It does not create/remove VMs or rebuild
images. Three Expected Machines were registered through NICo REST, and NICo's
site explorer subsequently created the three host/DPU machine pairs and
entered DPU firmware discovery. Failed Redfish probes to `.8`–`.10` are the
DPU OS addresses; working host BMCs are `.5`–`.7`, DPU BMCs `.11`–`.13`.
Do not add a BMC handler to those OS addresses to hide ordinary discovery
probe failures. The fresh DPU install, Kubernetes node enrollment, CNI/Multus
attachment, tenant traffic and recovery are not yet proven.

Fresh runtime exposed a first-boot ordering bug: the DPF branch restarted
hardware-init before persisting the SMBIOS DPU_SERIAL into its systemd
EnvironmentFile. Moved that append ahead of the service restart; the ordering
regression failed before and passed after. Deployed only the changed rendered
script, backed up originals, removed the verified partial example p0 bind
mount, and retried first boot on all three retained DPUs. The supervised
`vmctl1-real-dpf-serial-fix-1` passed on all three (exit 0, log retained, session
cleaned). Scout discovery completed and DPF advanced to DPU Cluster Config.
This changes the DPU OS parent: manually force rebuild it, re-export, and then
rebuild the control-plane child for a later clean-image run. Do not rebuild
the current retained deployment merely to continue diagnosis.

Two subsequent enrollment blockers are now evidenced, not inferred:

- SF binding fails with ELOOP. The hardware shim mirrored the loaded kernel
  mlx5_core.sf driver directory with a link back into the bus it overlays,
  making the link self-referential after mounting. A regression reproduces
  this; replace only the modeled SF driver's mirror link with its own control
  directory without writing through to the real kernel. Other mirrored real
  auxiliary driver directories have the same self-link pattern and require a
  preservation strategy before consumers of those drivers can use the view.
- DPF receives JSON `""` for DPU_BSP. The BMC binary already supports BSP and
  the guest environment contains 4.13.2, but the cached library/bmc parent
  supplied an older launch script omitting --dpu-bsp-firmware. This is NOT a
  missing Redfish handler and needs no new BMC source patch. Deploy the existing
  corrected launch script for this live run. For image acceptance, manually
  force rebuild the BMC parent, then its example child. Rebuilding only the
  child does not update its parent; do not change builder/core cache behavior.

Applying these in place under `vmctl1-real-dpf-hardware-fix-1`, retaining original
scripts/binaries per guest. The single main E2E runner remains active. Verify
repair outcomes and actual node enrollment before reporting success.

`vmctl1-real-dpf-hardware-fix-1` passed: all three SF driver repairs and all six
BMC BSP inventory checks succeeded. BMC stop/restart took its systemd timeout;
transient 404/refused connections disappeared after the new launcher started.
All three Kubernetes nodes joined and became Ready with OOB InternalIPs
192.168.50.8/.9/.10. DPF's firmware check advanced past the malformed inventory.
The installed CNI hashes on DPU 1 match the packaged adapter and mirror plugins;
all-node hashes and real attachments still need verification.

IMPORTANT CORRECTION: the old explanation for `invalid-network` was wrong.
Pinned DPF `internal/dpuservice/controllers/nad.go` adds it **unconditionally**
for interfaced services. `internal/pod-ipam-injector/controllers/podipam_controller.go`
removes it from pods only after supplying MTU/IPAM CNI args. It is not a
single-port missing-interface artifact. The previous script stalled while
trying to override it; DPF correctly reconciled the annotation back. Stopped
the exact stalled provision process, verified its driver exited 143 and both
remote PIDs disappeared, then inspected/cleaned the tmux session. All VMs stay.

Removed the service annotation bypass from provisioning; old helper entrypoints
now preserve DPF's gate. The lifecycle regression fails against the bypass
and passes after removal. Exposing the modeled host sysfs to the unchanged
SR-IOV plugin (the existing planned adaptation, moved ahead of service waits)
produced all 29 allocatable SFs on each of three nodes. Do not replace the
plugin with fake Kubernetes capacity or suppress DPF's pod-IPAM gate.

First-pass owner configuration is `configure-dpf-topology.sh`: select the HBN
configuration through DPUDeployment, remove p1/pf1 from that configuration and
its matching service chains, set the HBN SF count to its 16 remaining interfaces,
and give the p0 uplink chain MTU 9000 while retaining tenant chains at 1500.
No DPU/BFB/flavor field changes. The new focused transformation test and the
lifecycle/native-HBN regressions pass. Provisioning waits for the new HBN
revision instead of modifying stale generated annotations. Higher NICo
restart durability of these owner settings still needs validation, as do the
remaining HBN/agent pod-template hardware adaptations.

Real CNI progress after restoring the SR-IOV hardware view: all three NICo
DHCP pods are Running/Ready, each with nine Multus SF interfaces. Their pod
annotations have real CNI args `{mtu:1500}` and no invalid-network entry,
removed by DPF itself. All three installed OVS and mirror-plugin checksums
match the packaged binaries. This is actual DPF/SR-IOV/Multus attachment proof,
not yet host-to-host tenant traffic.

`vmctl1-real-dpf-e2e-resume-2` applied the single-port HBN configuration and
uplink-chain MTU through DPF owners, then failed on a pre-existing missing
closing brace in the target-cluster pf0hpf jq patch. Added a focused workflow
test that executes both real patch renderers against local kubectl stubs;
it reproduced the syntax error and passed after adding the brace. Verified
both remote runner PIDs gone, inspected/cleaned the failed session, and started
only `vmctl1-real-dpf-e2e-resume-3` on the same retained VMs.

FMDS repeated the previously recorded missing-iproute2 failure. The source
runtime recipe already installs it, but this control-plane's cached service
image predates that fix. Built a narrow live OCI package layer on the currently
published FMDS image, installing real iproute2 without changing its binary or
entrypoint; compared binary SHA256 before/after. Initial Docker access via the
OOB address failed HTTP-versus-HTTPS before any build. Retried through the same
registry's localhost endpoint, without Docker daemon configuration changes.
`vmctl1-real-dpf-fmds-runtime-2` passed, published
`nico/carbide-fmds:nico-local-iproute2-native` with digest
`0e0a85cdba2b47d3edfe6bef8187afccef9a17a3a0a83bf8e1b0746028fbb1e8`,
and selected its tag through DPUServiceConfiguration/carbide-fmds. No core
source patch. A clean image run must manually rebuild the changed NICo service
image parent before its descendants; the live package layer is validation,
not a claim that the cached parent was repaired.

FMDS recovered on all three nodes with the rebuilt package layer. HBN's new
revision (`doca-hbn-fg2xj`) then exposed another example bug: the shipped
Supervisor config contains duplicate `program: decrypt-user-add` sections,
but our rewrite used ConfigParser's strict default. Added the duplicate to
the regression fixture; the old script failed with DuplicateSectionError.
Use `strict=False`, matching Supervisor's own UnhosedConfigParser semantics
(https://github.com/Supervisor/supervisor/blob/4.2.5/supervisor/options.py).
The native-HBN and lifecycle tests now pass, including preserving unrelated
options and the last duplicate-section value. Updated the live ConfigMap
without restarting the E2E runner. All three native HBN init containers,
Supervisor setup, sidecars and main containers subsequently became Ready;
the real sidecars emitted their OVS add-flow operations.

`vmctl1-real-dpf-source-check-2` passed all example Go packages plus lifecycle,
native-HBN, owner-topology, host-link-owner, service-readiness and host-platform
checks. Inspected/cleaned that finished session. The sole active runtime
continuation is `vmctl1-real-dpf-e2e-resume-3`; it reached the DPU Ready waits.
DPF phases are now Ready for all three, but **OperationalReady is false**:
node-problem-detector says EmbeddedModeNotSet and service chains are not Ready.
Do not conflate phase Ready with a healthy dataplane or successful tenant test.

The HBN Application's selfHeal field has reverted to true under DPF ownership.
The current hostPID/mount/template adjustments survived long enough for initial
readiness, but are still not a durable reconciliation solution. Preserve this
acceptance gap. Also, the independent DPUServiceInterface for absent p1 still
recreates an invalid dpdk OVS port even after the single-port service-chain
configuration dropped it. Initial provisioning's one-time del-port is not a
root fix; resolve the obsolete hardware-interface owner instead of suppressing
the upstream CNI CHECK error or repeatedly deleting the OVS child port.

`vmctl1-real-dpf-e2e-resume-3` exited 1 at tenant configuration: Expected
Machine host-1 had machineId null and the REST machine list was empty. Verified
both remote driver PIDs gone and inspected/cleaned its session. No subsequent
E2E driver has been started. The host console proves exact ARM iPXE obtained
its second DHCP lease and called NICo's boot API, which replied that the host
interface was unknown. Do not bypass that API or invent a machine binding.

Subsequent live inspection supersedes the earlier Ready snapshot: all three
nodes lost their kubelet heartbeat around 05:48 UTC on September 10. DPU 1's
VM runtime restarted at 05:47:48.797 UTC, its console loaded the PXE DPU
installer, and its installed OS booted at 05:49:46 with a fresh filesystem.
The old DPU image's missing-serial bug returned, erasing the live hardware
repairs. NICo remained in WaitingForNetworkConfig. The exact historical
restart caller was not recovered from the rapidly rotating API logs; pinned
NICo code explicitly restarts after staging the DPU UEFI password, but that
source path alone is not proof of this particular invocation. Old Spark tmux
E2E panes were inspected: they are dead, not competing runners.

Concrete BMC root cause: the installed system still advertised a consumed
BootSourceOverrideEnabled=Once, target UefiHttp. Its persistent BootOrder
already selected disk (Boot0040=ubuntu0) before network (Boot0000). The
external libvirt backend never receives the simulator's BootCompleted event;
its existing persistent-order patch therefore reapplied the stale override
on a later reset. Cleared only that consumed override through Redfish PATCH
on the three live DPU BMCs, without rebooting or changing persistent order.
The Redfish Once contract is documented in DMTF DSP0268, section
BootSourceOverrideEnabled: https://redfish.dmtf.org/schemas/v1/DSP0268_2025.2.pdf

Added **separate** once-libvirt-boot-override.patch, wired into BMC build/test,
and bumped its downstream revision to 9. No NICo core or vmctl/builder change.
`vmctl1-bmc-once-regression-1` passed: new test failed against existing patches
with "On left Once armed", passed after the fix, and all five libvirt tests
passed. Covers all boot-capable actions, the second disk boot, Continuous,
failed resets and power-off. OCI vm9 has NOT been built/deployed yet; current
BMCs remain vm8 with the consumed override repaired live. Manually rebuild
the BMC parent and descendants for image acceptance; do not assume child
builds refresh parents.

`vmctl1-real-dpf-restore-1` stopped because the failed first boot left its
partial p0 sysfs bind mount hiding the real fabric PCI identity. After it
exited, added the same exact-target/source-validated unmount used by the
earlier serial repair. `vmctl1-real-dpf-restore-2` passed all three retained
DPUs: restored the validated first-boot script and hardware-init binary,
completed Scout registration, and resumed the DPF agent. Original guest
files are backed up under /var/tmp/nico-local-restore.*. Both sessions were
inspected/cleaned. DPF agent subsequently completed its operations and
started kubelet; actual node/service readiness must be rechecked. No tenant
traffic or reconciliation recovery success is claimed.

The reinstalled filesystems also lost /var/lib/kubelet/config.yaml while DPF
retained KubeletConfigured=True. Its unchanged agent skips kubelet setup on
that status alone. `vmctl1-real-dpf-kubelet-restore-1` verified the missing
files, stopped the agent/kubelet, removed only that stale condition with
resourceVersion/condition JSON tests, and let DPF perform its real join again.
It passed on all three nodes, which became Ready. This is recovery from the
accidental reinstall, not a normal provisioning step or forged Ready status.

BMC validation: the first full Cargo invocation used the wrong working
directory and missed upstream's tokio_unstable configuration; rerunning from
the source root fixed that tooling error. The full suite then lacked ipmitool.
`vmctl1-bmc-full-regression-2` passed 92 library and 10 main tests with only the
real_ipmitool_resets_chassis integration test explicitly skipped. The ARM OCI
build `vmctl1-bmc-once-build-1` passed and published vm9, digest
ad9752a149712b2878433ca1c951aa27fcdd4763f61d56c9be12999ade61e53c.
The VM parent is still old: manual BMC parent/child rebuild remains required
for clean-image acceptance. Deployment of the OCI repair is tracked separately.

Added a firmware-boundary query to the example mlxconfig Go binary. NPD uses
the MST alias with `q INTERNAL_CPU_MODEL`, which the old shim rejected. The
query reads DPF's persisted NVConfig for the modeled PCI device and reports
the configured enum; missing/unknown values fail instead of claiming health.
The regression failed before and passed after, including non-mutating reads.
Live rollout and actual NPD condition recovery are still to be verified.

Current NICo agent logs still say config_path=default and reject insecure
discovery because machine_interface_id is absent. The live pod template lost
the example's --config-path argument although its hostPath mount remains.
Investigate the actual chart owner/configuration before treating another
one-time child patch as a durable repair. Kubernetes Ready is not NICo
discovery, native HBN readiness, or tenant connectivity proof.

### Retained-lab follow-up, September 10 around 06:33 UTC

The user's current direct authorization covers all genuine tools' internal
Git operations for the remainder of this session. Preserve across compaction.
It does not authorize direct workspace Git commands, commits, or pushes, or
wrappers created to evade that boundary. No direct Git operations were used.

`vmctl1-real-dpf-mlxconfig-1` passed on all three DPUs. Each now runs the
tested ARM binary with SHA256
eb4f108fcdaa2de3e69618f9de9e3ce16019bdee5ba79f2285acb9e3ce0754e1 at
/usr/local/sbin/mlxconfig and reports DPF's persisted EMBEDDED_CPU(1).
Original binaries remain in /var/tmp/nico-local-mlxconfig.* per guest.
This does NOT yet clear NPD: its actual check expands /dev/mst/mt*_pciconf0
in the container, which has no /dev/mst mount, before nsenter. The literal
wildcard reaches the host utility and is correctly rejected. A read-only
probe expanding the same wildcard after entering the host mount namespace
returns the real configured mode. Do not invent wildcard-device support or
mark the node healthy. Decide a declarative hardware-device mount or an
explicitly authorized upstream NPD script fix; neither was applied here.

The BMC OCI rollout exposed two errors in the temporary rollout script,
not additional BMC feature defects. Both first attempts returned HTTP 400
because they wrote BootOrder on ComputerSystem, while this BlueField profile
requires its Settings resource. Disk-first order was already intact; the
corrected script asserts that order and only disables the consumed override.
The third attempt exited 0 but had an invalid readiness guard: HTTP answered
from the old vm8 container briefly during replacement. Its PASS text is NOT
accepted as deployment proof. Added exact running-image checks before accepting
HTTP readiness, then `vmctl1-real-dpf-bmc-vm9-4` passed all three. Independent
podman inspections also show vm9 running on all three DPU BMCs. All DPUs stayed
On, disk-first and override Disabled. No power/reset request was issued.
All four rollout sessions were inspected and cleaned after final review.
Host BMCs remain vm8. Parent/child images and VM config-drive inputs are still
old; this is an in-place repair, not clean-image/reboot persistence acceptance.

`vmctl1-real-dpf-source-check-3` passed all example Go packages and the explicit
dpf-lifecycle, native-hbn, dpf-owner-topology and host-link-owner workflows.
Inspected/cleaned its session. All 14 VMs remain running with unchanged DPU
runtime start times from 05:47 UTC; no E2E driver was restarted.

Discovery investigation confirms the earlier pending decision, rather than
authorizing another child patch. The actual source enables
allow_insecure_discovery=true in prepare-core-values.py; attach-nico.sh even
requires it with the incorrect explanation that it concerns BMC certificates.
Pinned NICo documents this as an integration-test source-IP bypass, unrelated
to BMC TLS. It requires an explicit interface UUID. Normal discovery uses the
request source IP and may avoid the example's per-node config mount entirely.
The running API LoadBalancer has externalTrafficPolicy=Local. A bounded
tcpdump at 06:32:50 UTC captured DPU3 192.168.50.10 reaching the actual API pod
10.1.96.20:1079 unchanged on both nico-vm-oob ingress and Calico egress.
This proves source-IP preservation for the current host-networked agent path;
it does not yet prove NICo's database ownership lookup or pod-network-only
discovery. No discovery setting, chart, API source, or agent source was changed.

Recommended next bounded decision: authorize validation of normal NICo
IP-based discovery (allow_insecure_discovery=false) on this retained stack,
with corresponding source regression/configuration updates if successful.
Do not activate unrelated chart signing/supplemental features to obtain a
config-path argument. The plan previously left this discovery-mode decision
explicitly open; tool-internal Git authorization does not decide it.

Other acceptance gaps remain: HBN pods on nodes 1/3 fail Multus sandbox setup
after the reinstall (node3 reports deviceID is not set), FMDS on nodes 2/3
restarts, VF representor/service-chain and absent p1 ownership issues remain,
and consumer hardware mounts/template changes still need reconciliation-safe
ownership. No tenant host-to-host traffic, complete service recovery, or
reconciliation durability success is claimed.

The user authorized the bounded normal-IP discovery experiment on September
10: change allow_insecure_discovery to false on the retained stack, preserve
a rollback copy, observe actual agent registration, and update local example
configuration/regressions after validation. This does not authorize NICo/DPF
source patches, a replacement chart, new VM creation, or a fresh E2E deployment.

### Normal discovery experiment, September 10 around 09:30 UTC

Partial validation only: the API is Ready with normal source-IP discovery,
and DPU1's real Scout registration succeeded. The unchanged containerized
DPU agent has NOT yet registered without its interface-ID override; no native
HBN or tenant networking success is claimed. Do not equate Scout's successful
request (which still supplied its ordinary interface UUID) with proving the
agent's default/no-UUID request.

Backed up both site-config aliases, the API Deployment and the DPF owner
resources in control-plane guest `/var/tmp/nico-normal-discovery.dYaojiZP`.
Changed only `allow_insecure_discovery = true` to `false` in both ConfigMap
keys and restarted only `deployment/nico-api`. The first 240-second rollout
wait expired while the old API pod used its 240-second termination grace;
the subsequent wait succeeded without another restart. Current API pod is
`nico-api-6ddfd858f5-hp9pf`; its mounted site config explicitly contains false.
The original ConfigMap is `site-before.json` in that backup directory.

Readiness inspection exposed another pre-existing reinstall, not a reboot
issued by this experiment. All three kubelet heartbeats stopped around
07:19 UTC; all three DPU VM runtimes restarted around 08:48:45–46 UTC, before
this turn's API change. DPU3's console loaded the PXE DPU qcow imager and its
installed OS booted around 08:50 UTC with a fresh filesystem. The live
hardware/first-boot and kubelet repairs were lost again. All three DPU BMCs
still run vm9; DPU3 advertises disk-first BootOrder and override Disabled,
while `vm inspect` reports `boot_once_network: true`. The exact restart
caller and why network boot was armed are NOT established. The Once patch's
unit tests and image rollout are not reboot-persistence acceptance proof.
Do not declare this fixed or attribute it to Ubuntu/AAVMF without evidence.

Recovered ONLY DPU1 for this bounded experiment using the already validated
first-boot serial ordering and hardware-init SF-driver repair. Original files
are in that guest's `/var/tmp/nico-local-restore.EOLcectu`. Real Scout
registered machine
`fm100ds0q531u9qf76b0c2ho01of4lpv4rttf7km2tsnj52uilrtcgdo9b0` through the
normal discovery handler. Removed only the stale KubeletConfigured condition
after verifying that the reinstalled guest lacked kubelet configuration;
the unchanged DPF agent owns the actual kubeadm join.

That join then hit a separate expiry problem: pinned DPF issues two-hour
bootstrap tokens, the old token was absent from the cluster, and kubeadm
reported that cluster-info lacked its JWS signature. Renewed only the
existing DPF-issued node1 bootstrap credential with the standard Kubernetes
bootstrap Secret contract and another two-hour expiry (11:18:27 UTC).
Did not change the DPF join command, run kubeadm join manually, create a
long-lived credential, or add an example join generator. DPF subsequently
joined node1, which became genuinely Ready at 09:18:34 UTC. Nodes2/3 remain
NotReady; old Running pod phases there do not represent live health.

The API restart also exposed a concrete reconciliation regression in the
example's earlier live adaptations. Comparing the saved pre-restart owners
with the current owners shows changes in exactly these existing objects:

- DPUDeployment/nico-deployment-v2: serviceChains changed; p1/pf1hpf returned
  and the p0 chain MTU reverted from 9000 to 1500.
- DPUServiceConfiguration/doca-hbn: interfaces and startup configuration
  reverted from the single-port adaptation to the two-port inventory.
- DPUServiceInterface/pf0hpf: interfaceType changed from patch to pf and
  pfID=0 returned, while the old br-vpc patch fields remain in the merged
  object. This is conflicting declared topology, not merely a lost pod flag.

At 09:10:24–25 UTC, DPF/Argo began deleting old HBN revision doca-hbn-fg2xj
and agent revision carbide-dpu-agent-66npw. Node1 recovery allowed its old
agent pod to disappear. The replacement revisions are doca-hbn-6ddz8 and
carbide-dpu-agent-llj5k, but the node service-version labels still select the
old revisions. The deleting old and unselected new agent DaemonSets both
report desired=0. The old Applications await deletion; the new Applications
report Healthy with zero scheduled pods. Do not treat that as service health,
rewrite node ownership labels, strip finalizers, or start a replacement agent
outside DPF to bypass this gate.

Node1's current DPU phase is `Node Effect`, with NodeEffectReady=False,
hold=true, and the new agent/HBN revisions among its maintenance requestors.
Its Ready=True condition alone is therefore insufficient. Do not release
this maintenance hold before the intended owner topology has been settled.

This discovery-only authorization does not resolve the topology/ownership
decision. The pinned NICo configuration reference retains both physical p0
and p1 even with a configurable intercept PF/VF inventory. Do not assume that
an extra Helm value removes all DPF owners for an absent physical port. A
durable topology/consumer adaptation and controlled held-service recovery
must be planned before broadening this experiment. The current live site
also predates several already-local chart settings: deploying those is a
distinct reconciliation step, not a discovery-mode flag change.

Prepared red regressions in the example's self-hosted-control-plane Python
test and `tests/normal-discovery/test.sh`: DPF false/PXE unchanged, restoration
of chart-owned agent args, removal of only the example identity mount, and
attachment-mode validation. They deliberately still fail against the old
renderer/provisioner; production source changes remain pending the promised
agent validation. Do not report these tests as passing or the source fix as
implemented. Preserve chart-owned signing/supplemental config-path arguments
when the identity override is removed.

The finite normal-discovery, node1-recovery and bootstrap-renewal tmux jobs
were inspected and cleaned after their results. No fresh E2E driver, VM
creation/replacement, image rebuild, core/builder source patch, or direct Git
operation was performed in this experiment. Keep the 14 retained VMs and the
rollback/evidence files. Parent images remain stale and require explicit
manual parent-then-child builds when clean-image testing is authorized.

### Topology ownership follow-up, September 10 around 09:40 UTC

The user authorized expanding the work to the topology ownership and held
rollout. This authorizes an in-place investigation/recovery, not NICo/DPF
source patches, destructive DPU reprovisioning, or an unreviewed hardware
topology migration. A separate question about that migration is pending.

`vmctl1-held-node-recovery-1` exited 0. Restored the previously validated
first-boot/hardware repairs on DPUs2/3 and invalidated only their demonstrably
stale KubeletConfigured markers. Their unchanged DPF agents performed the
real joins. Renewed only the missing DPF-issued two-hour bootstrap credentials;
new expirations are 11:36:56 UTC (node2) and 11:38:01 UTC (node3). Backups are
`/var/tmp/nico-local-restore.FaqqAB0n` and
`/var/tmp/nico-local-restore.RCKWT0wR`, respectively, inside those guests.
All three nodes are now independently confirmed Kubernetes Ready. Old agent
66npw and HBN fg2xj DPUService revisions finished deletion normally after the
nodes returned. No pod force deletion, finalizer stripping, hold release,
new VM, or guest reboot was needed. Neither new-revision Application health
nor node readiness proves agent registration or tenant connectivity.

Fixed a directly reproduced local selection bug in `wait_for_dpu_daemonset`:
its scheduled-first and first-item-fallback paths could select a deleting
DaemonSet. Filter deleting revisions before either choice, and keep polling
if none remain. The explicit `tests/daemonset-selection/test.sh` reproduced
the failure before the fix and passes afterward; it also covers stale
positive desired counts, zero-desired fallback, and waiting for a replacement.
Wired it into the example's dpf-lifecycle workflow. This is a selection fix,
not a claim that post-render patches now have durable ownership.

The first full lifecycle workflow stopped before testing because an overly
restrictive GOSUMDB=off setting blocked Go toolchain checksum verification.
The corrected `vmctl1-dpf-selection-regression-2` exited 0 using normal module
proxy/checksum verification and `GOFLAGS=-buildvcs=false`. Both test sessions
and the recovery session were inspected before cleanup. The separate
normal-discovery red tests from the preceding experiment are still pending;
this successful lifecycle workflow does not make them pass.

Verified root configuration/migration boundaries from the pinned NICo source:

- `crates/dpf/src/sdk.rs` builds p0 and p1 unconditionally, including with a
  configured intercept inventory. The default inventory additionally includes
  pf1hpf. There is no discovered single-physical-port configuration knob.
- `vmaas_config.bridging.host_representor_intercept_bridging` is the supported
  NICo-owned path for the host-PF bridge. Its typed `dpf_interface` identifies
  the selected PF/VFs; NICo then creates the Patch ServiceInterface and service
  chains consistently. Do not keep changing a generated PF owner into a Patch
  owner after NICo starts.
- NICo explicitly requires controlled ServiceInterface cleanup and DPU
  re-ingestion for ANY intercept-inventory change, even if a flavor hash can
  be kept equal. Do not bypass this by adjusting SF reserve or relabeling
  existing nodes. PF-only inventory is a possible bare-metal-lab target, not
  a silently approved removal of VMaaS/VF coverage.
- `nico-admin-cli dpf service-sync list/release` is the documented operator
  recovery path for a host that cannot reach Ready. Release by exact host
  machine ID only after checking it is unassigned. NICo retains its check
  that every DPU matches the declared OS/flavor; a deferral is not success.
- The repository's ARM backend does NOT support live NIC attachment. Existing
  stack-managed VMs must get appended NICs through stack reconciliation, which
  restarts unsupported runtimes. Direct `vm network attach` is not valid for
  these stack-owned guests. Do not use QMP or a lower-level workaround.

Proposed migration boundary (NOT executed): retain the existing stack and
control plane; model actual second DPU-to-ToR links, not dummy p1 netdevs;
declare the selected host-PF/VF bridge inventory in NICo's site configuration;
make the virtual-hardware packaging consistent with the resulting flavor;
manually rebuild changed parents before their descendants; then perform the
documented cleanup/re-ingestion on the selected DPUs. Inspect stack changes
before applying any restart and refuse unrelated image/machine changes.
First resolve the known unintended-network-boot/reinstall risk so a restart
cannot erase validated repairs unexpectedly. Preserve the newer hbn-ip/Go
CNI adapters and the real HBN/NVUE dataplane throughout.

Acceptance order after an approved migration: show NICo-generated owner
specs agree with the real modeled links; show an API restart leaves those
owners unchanged; release the exact held host through NICo's native command;
prove unchanged DPU-agent registration with normal discovery and no example
interface-ID override; then prove actual HBN/SFC readiness and host-to-host
curl/nc traffic. Native consumer mounts/supervisor adaptation, missing-device
handling, and source/image parity remain separate checks, not solved merely
by adding a second NIC. Do not start reprovisioning while this decision is
unanswered, and do not claim the networking deliverable complete.

### Controlled migration authorization and cold-start blocker, September 10

The user's subsequent "yes" authorizes the proposed controlled migration:
retain the existing lab/control plane, add actual second DPU uplinks, use
NICo's supported host-representor intercept configuration, and restart and
reprovision the selected DPUs as required. It does not authorize core/builder
changes, replacing the installed vm daemon, direct hypervisor/state edits,
or dropping VF coverage. The migration question above is now answered.

Preflight found a separate, concrete cold-start problem before any migration
mutation. `internal/backend/qemu/qemu.go:229` constructs the launch request
with `machine.BootOnceNetwork || machine.PendingBootOnceNetwork`. The image
flag is permanent resolved machine intent, not the consumed BMC request.
Both the host and DPU-target example images set `vm_boot_once = "network"`.
Consequently, clearing the BMC's pending flag cannot prevent network-first
boot on a new VM runtime when that image flag remains true. The runtime's
one-shot disarm handles a reset within that process, not the next cold start.

This is not inferred solely from the checkout: read-only disassembly of the
installed Spark `/home/devtech1/nico/vm/bin/vm` confirms the same OR at source
line 229 (load the first boolean; if true return true, otherwise load the
adjacent pending boolean). Its recorded source path is
`/home/devtech1/vmctl-dpf-media.XP1Rbg/internal/backend/qemu/qemu.go`.
The installed client matches the running daemon. Build provenance reports
revision/build-time unknown, so no source revision is asserted. DPU1's actual
process launch arguments have network bootindex=1 and disk bootindex=2;
its retained image intent has boot_once_network=true. Reading these arguments
did not invoke QEMU, QMP, or change runtime boot properties. This establishes
the cold-start re-arming mechanism, NOT who initiated the earlier 08:48 restart.
The installed build's recorded source directory is still present and contains
the same expression. Current DPU1 inspection confirms pending=false and no
queued restart; its BMC's supported `dumpxml --inactive power-target` read
returns `<boot dev="hd"/>`. The permanent image flag nevertheless remains
true. No fresh reboot was used to reproduce the destructive consequence.

The installed restart/machine CLI exposes no retained-machine image-boot
override. Stack comparison classifies this image-derived field as requiring
recreation (`internal/stack/change_policy.go`, `internal/stack/up.go`), so
rebuilding the target image with a different default does not repair the
existing machines in place. Do not edit the state database, replace the
daemon, fake firmware devices, or bypass NICo boot selection to hide this.
The authorized in-place ARM NIC migration requires a cold restart and is
therefore paused at this CLI/core boundary pending direction. No new test,
image build, guest restart, reprovision, or VM replacement was issued in this
preflight; all 14 retained VMs are running. No networking success is claimed.

A targeted core fix, if separately authorized, must preserve initial network
boot and explicit BMC one-shot requests while preventing a consumed image
default from re-arming on later cold starts. Required regression cases include
initial boot, ordinary cold restart after disk selection, a new explicit PXE
request, failed launch/retry, and restart-intent persistence. Core development
and deployment require their own approved workflow; they are not implicitly
part of this example migration authorization.

The user subsequently explicitly authorized making this core fix, deploying
it, and proceeding with the retained-lab migration. This is a narrow exception
to the core-change prohibition, not permission for unrelated core/builder or
NICo/DPF patches. No Git operation is authorized by this request. Validation
uses the deploy-vmctl-vm skill before the authorized Spark deployment.

Implementation reuses existing pending/restart fields, with no state/YAML
schema change: seed pending from the image only at new machine creation, and
launch from the selected pending/reserved request only. Do not re-arm legacy
records on upgrade; legacy never-started PXE targets need an explicit BMC
network request. Keep image metadata unchanged for stack comparison. This
compatibility policy protects existing installations whose old stopped state
does not record whether an initial network boot was already consumed.

### Core boot-once implementation and isolated validation, September 10

The local implementation now seeds `PendingBootOnceNetwork` in
`internal/app/machine.go` and removes the immutable-image OR from
`internal/backend/qemu/qemu.go`. Domain comments and
`docs/machine-specification.md` document initial, BMC, clone, and legacy-record
semantics. No database/YAML schema change or builder modification was made.
New app/backend regressions failed before the fix (missing initial pending
request and re-armed disk selection on both architectures). The broader app,
QEMU client/backend, lifecycle, state, VMD, reconcile, stack, and machinespec
suite subsequently passed. Lifecycle coverage includes failed launch/retry,
repeated cold starts, immutable image intent, and reserved restart requests;
clone coverage preserves image intent without inheriting pending requests.

Validation outer VM: `vmctl1-boot-once`, through the matching local installed
`/usr/local/bin/vm` and `/home/awrenn/.config/vm`, launched with the
deploy-vmctl-vm skill using `library/vmctl-dev:latest`, 6 vCPUs/12 GiB and
verified nested KVM. Checkout snapshot `/home/vm/src/vmctl`, inner state
`/home/vm/src/vmctl/.state`. `just build`, isolated host setup and doctor
passed. No Git subprocesses: GOFLAGS=-buildvcs=false, explicit module proxy
and checksum service. Only the installed host client manages the outer VM;
only its checkout-built inner client manages inner workloads.

Scratch scripts and the explicit smoke fixture are retained in
`/tmp/vmctl1-boot-core.Nbn7W0ej`. The first acceptance attempt failed before
creating guests because the fixture omitted readiness metadata. The second
booted successfully but its commandless SSH probe inferred an installer reboot
from the image preference; this non-installing smoke fixture needs the base
Ubuntu image's explicit sshd-vsock readiness command. Stopped the exact test
driver both in tmux and inside the outer VM before deleting that disposable
test guest and rerunning. Existing commandless-probe reboot inference remains
unchanged by this narrow core fix; do not mistake the fixture adjustment for
a fix to that separate readiness policy.

Also enabled systemd lingering only for user vm in the disposable outer VM:
it was disabled, causing the outer user's daemon to stop between SSH sessions.
Spark already has lingering enabled; no Spark login/session settings changed.

`vmctl1-boot-once-accept-3` exited 0. Real nested-KVM validation passed initial
network-first launch, subsequent stop/start and restart with disk-only boot
priority, explicit BMC network selection/reset, and the following disk-only
restart. Guest boot IDs changed and a disk marker survived. The two inner test
VMs were removed through stack down. This is boot-selection/lifecycle acceptance,
not a real PXE installer or ARM firmware acceptance test. Both architectures'
request construction have regression coverage; Spark's ARM cold boot remains
to be checked after deployment. Outer VM cleanup is still required.

Race/recovery tests passed backend/client QEMU, lifecycle, VMD and state. The
application cancellation matrix hit the initial five-minute test limit while
progressing through frozen-forced cases; it reported no assertion failure
before timeout. Rerunning that package alone with the repository's fifteen-
minute allowance as `vmctl1-boot-once-recovery-app`; do not claim it passed
until that job finishes.

ARM candidate built with `just build` in a separate outer-VM snapshot
`/home/vm/src/vmctl-arm64` (CGO_ENABLED=0). Candidate SHA256:
`0c11acb6d7e2280dbe24a896da6d349fc7825696317184d98fa99f434c302e9c`.
Staged, NOT YET DEPLOYED, in Spark
`/home/devtech1/nico/vm-boot-once.rBxQKEwm/vm.candidate`. Prepared deployment
script there preserves the old binary and guest inventory, atomically replaces
only the installed vm executable, restarts only the daemon, verifies its actual
running executable hash, and compares all 14 guest IDs/disks/PIDs/generations/
start times. The source comparison against the installed binary's source
directory found only the authorized boot edits plus a pre-existing legacy
NVUE adapter allowlist change (`bridge`); that adapter is not linked into vm.
cmd sources and go.mod/go.sum match. No shim binaries will be installed by this
deployment. Existing service wrapper/affinity/host dependencies remain intact.

While validation ran, all three Spark DPU runtimes restarted at
10:18:52–53 UTC, before any candidate deployment. New PIDs 3053974/3054176/
3054097. This was not an agent-issued restart. The exact initiating controller
and whether each guest reinstalled need fresh log evidence; do not conflate
this with the later authorized daemon deployment. All lab VMs remain retained.

The rerun `vmctl1-boot-once-recovery-app` passed in 319.9 seconds. The outer
validation VM and both inner test guests were removed through the skill/CLI;
all completed test sessions were inspected and cleaned, with durable host logs
retained. No validation VM remains running.

`vmctl1-boot-once-deploy` exited 0: candidate deployed to
`/home/devtech1/nico/vm/bin/vm`, actual daemon PID 3098086 verified against the
candidate SHA256. Only the daemon was restarted. All 14 guest IDs, disk and
config-drive paths, PIDs, runtime generations and start timestamps are exactly
unchanged across deployment. Old executable `vm.previous`, hash manifest,
service definition and before/after guest inventories are retained in
`/home/devtech1/nico/vm-boot-once.rBxQKEwm`. No builder, NVUE-shim, host-dependency
or service-wrapper replacement was deployed.

Fresh NICo API logs show the existing WaitingForNetworkConfig retry policy
now schedules the next DPU reboot around 11:48:52 UTC. This aligns with the
10:18:52 restart interval but is not a captured original reset request. Logs
also expose a separate native DPF query failure: deserialization lacks required
`deploymentMode`. Investigate this contract/configuration issue during the
owner migration; the boot fix does not solve it and no NICo source patch is
authorized. Source-image/owner migration and real tenant networking are still
unfinished. Next: verify an existing Spark ARM DPU's cold disk boot, then resume
the authorized second-uplink/intercept migration.

`vmctl1-boot-once-spark-arm` subsequently passed and was cleaned. A controlled
graceful cold restart of only the retained `nico-local-dpf-dpu-1` produced an
ARM launch with disk bootindex=1 and no NIC boot index; the installed OS returned
with a new boot ID and `/var/tmp/vmctl-boot-once-disk-preserved` intact. The image
preference stayed true and pending stayed false. Thus the repaired cold-start
behavior is now validated on Spark, not just by x86 isolated acceptance and
ARM unit tests. Evidence (before/after VM state, BMC disk selection, guest boot
IDs, launch priority and console) is in the existing Spark deployment backup
directory. Core source/tests/docs were also synced to the retained Spark
example checkout; no Git operation or commit was performed.

### New compatibility decision before topology re-ingestion

The missing deploymentMode error is a concrete NICo/DPF API contract mismatch,
not an absent user setting in the currently deployed chart:

- Pinned NICo's vendored `DPFOperatorConfig` CRD requires
  `spec.deploymentMode`, and its SDK generates types from that schema.
- The live v26.4.0 `DPFOperatorConfig` CRD has no such property and does not
  preserve unknown spec fields. Its only required spec field is
  `provisioningController`. The live config has no deploymentMode either.
- The v26.4.0 DPU CRD likewise lacks the newer status.deploymentMode property;
  the pinned NICo schema describes that property as controller-owned.
- `find_outdated_dpus_dpf` first calls `dpf_operator_config_is_ready`, which
  reads this typed config. The API repeatedly logs a missing deploymentMode
  deserialization error instead of evaluating native operator readiness.
- NICo's own manual still defaults operator installation to v26.4.0, so using
  that documented version alone did not prevent the vendored-schema mismatch.

Do not attempt to solve this by patching an unknown property into the old CRD,
fabricating operator/DPU status, or adding an example API-translation proxy.
The operator also currently reports genuine system-component readiness failures
(flannel and node-problem-detector); those remain separate from deserialization.
This error is proven in the outdated-DPU/readiness query; do not claim without
further evidence that every DPF RPC or dataplane operation fails because of it.

Before a destructive topology re-ingestion, align the NICo/DPF API versions or
obtain explicit authorization for a narrowly scoped NICo compatibility patch.
The latest core exception was for vmctl boot-once behavior, not NICo source.
No DPF operator upgrade, NICo source patch, CRD mutation, second-uplink topology
change or re-ingestion has been performed during this core-fix turn. The core
fix is complete/deployed/validated; tenant networking remains unproven and the
broader example migration awaits this compatibility decision.

Checked the latest published DPF point release, v26.4.1 (released August 31),
against its official tagged `api/operator/v1alpha1/dpfoperatorconfig_types.go`:
`DPFOperatorConfigSpec` still has no deploymentMode field. A 26.4.0 -> 26.4.1
upgrade alone therefore cannot resolve this decoding failure. References:
https://github.com/NVIDIA/doca-platform/releases/tag/v26.4.1 and
https://raw.githubusercontent.com/NVIDIA/doca-platform/v26.4.1/api/operator/v1alpha1/dpfoperatorconfig_types.go.

The native readiness function only examines metadata generation and status
conditions; it does not use deploymentMode. Proposed separate NICo exception:
make that read compatible with the released DPF API, retaining the existing
Ready/current-generation gate, with a regression fixture from the actual
26.4.0 response. Do not invent a deployment mode, relax readiness, or mutate the
live CRD. Exact implementation still needs review/authorization; none applied.

Final retained-host check: all 14 VMs running; installed client and actual
daemon executable both still match the deployed candidate SHA256. DPF remains
v26.4.0 and genuinely NotReady because flannel and node-problem-detector services
are not ready. Fixing decoding will not by itself fix those component failures
or establish tenant connectivity. No topology re-ingestion was started.

### Networking resumed; readiness recovery and authorization boundary

Correction to the preceding compatibility decision: following the caller in
`crates/api-core/src/machine_update_manager/dpu_nic_firmware.rs:325` shows that
`fetch_dpf_outdated` treats this scan as best effort, logs a warning, and returns
an empty update list on failure. It is not a global provisioning/networking
readiness gate. The prior real run did enroll three DPU nodes and exercise
DPF/Multus attachments and HBN readiness. Do not require a new NICo source
exception before continuing networking merely because this background scan
fails. No NICo compatibility patch is authorized or needed for this preflight.

The user asked to proceed with the network test. Checked installed Spark
client/daemon identity, all 14 retained VMs, remote processes/locks, and local
and remote tmux panes before starting. Old remote E2E panes are dead, not active
drivers. `vmctl1-network-preflight-1` inspected DPF/guests; it exited 255 at host
1's vsock SSH timeout and was inspected/cleaned. Source/evidence scripts are in
`/tmp/vmctl1-network-resume.vJXmoSht`; durable logs are under
`/home/awrenn/.local/state/codex-tmux/`.

Fresh evidence at 10:47 UTC: all three DPU nodes had stopped heartbeats around
10:14-10:17, before the old 10:18 runtime restart. Their kubelet configuration
was absent. All three unchanged DPF agents repeatedly failed certificate CSR
creation with Unauthorized. Existing host-cluster DPF agent bootstrap tokens
had expired at 09:03:36-41 UTC. DPU1 had raw enp interface names after its cold
restart; DPUs2/3 still had the known hardware-init failure. This is recovery
from the earlier reinstall, not evidence that the new vmctl cold-boot fix
failed or caused the reinstall.

`vmctl1-network-recovery-1` exited 0 and was inspected/cleaned. Restored the
already-validated first-boot/hardware binary on all three retained DPUs, with
per-guest backups under `/var/tmp/nico-network-recovery.*`. Renewed only the
expiration of each existing DPF agent bootstrap token, using DPF's four-hour
contract, through 14:51:32 UTC. Credential values, groups and RBAC were unchanged
and not printed. Existing DPU-cluster node-join tokens were present and were
left unchanged. After checking kubelet config was absent, removed only the
previously validated stale KubeletConfigured completed-step marker; unchanged
DPF agents recreated configuration and performed the real joins. No Ready
status was written. All three nodes independently report Ready=True with fresh
10:52:49 UTC heartbeats. No guest reboot, VM replacement or hold release.

Scout's ordinary UUID-bearing registration also completed during first boot;
this still does not prove the no-interface-ID DPU-agent discovery path. Scout
logs include missing modeled PCI enumeration/TPM warnings and a server-cert
verification warning; do not hide them or claim complete hardware/TLS fidelity.

Networking remains untested: HBN and NICo DPU-agent DaemonSets both have desired
count 0 because the native rollout holds remain. ToR BGP peers are all Idle.
Host1 is in the UEFI shell after NICo's exact ARM iPXE successfully obtains
DHCP/calls its boot URL but receives "unknown host interface, not PXE booting".
Do not replace NICo boot selection with an installer fallback or claim the host
is running its tenant OS. The approved native dual-uplink/intercept inventory
migration, service recovery, enrollment and tenant traffic gates remain ahead.

Before activating native HBN/NVUE configuration, resolve its known internal
Git permission requirement. The user's more recent explicit AGENTS instructions
require current direct authorization even for indirect Git and forbid relying
on prior turns; these supersede the historical September 9 standing-permission
note above. Needed scope is NVUE's container-local `/var/lib/nvue/config`
revision store: add, native unsigned commit, log and forced revision/apply tags;
no workspace Git, remote updates or signing-key access. No such operation was
invoked by this recovery. Do not launch another driver while a previous one
is active. All our finite jobs are stopped; the retained lab stays running.

### Native NVUE authorization and dual-uplink migration (September 10)

The current direct `authorized` reply permits NVUE's native container-local
Git add, unsigned commits, log and forced revision/apply tags in
`/var/lib/nvue/config`. It does not permit workspace Git, Cargo/Buildx Git,
source fetches or remote updates. No workspace Git has been run.

Local first-pass changes now declare two isolated ToR wires per DPU while
preserving all existing NIC identities/order and the config-drive environment.
The DPU image discovers its second uplink by exact MAC from its existing factory
identity, persists p1 naming and leaves routing to native HBN. ToR FRR/networkd
configuration includes all six links. Source site rendering now declares the
native PF plus fourteen VF intercept bridges and disables integration-test
discovery in DPF mode. Dual-uplink layout/discovery and five site-renderer tests
pass; source image rebuilds, live owner migration and tenant traffic do not yet.

Preflight found a separate vmctl limitation: stack up compares BMC-managed media
attachments with YAML volumes and rejects the consumed provisioning CD as a
volume change. Imperative NIC attachment rejects stack-owned machines too.
No core workaround or patch is authorized. The normal firmware-media consumer
already supports absent media on an installed OS, retaining its cached seed.
For this retained-lab migration, back up the seeds, eject consumed ConfigCd
through normal Redfish, then reconcile only the declared NIC additions.
Future native DPF reprovisioning will supply new media. Keep VM IDs/disks and
the control-plane runtime unchanged; record the exact migration result below.

Migration attempt result at 11:21:44 UTC: stopped before stack reconciliation.
`vmctl1-dual-uplink-migrate` and the instrumented
`vmctl1-dual-uplink-resume` both exited 1; both were inspected and cleaned.
Durable logs remain in `/home/awrenn/.local/state/codex-tmux/`.
All three installed DPU seeds/configuration were backed up in each guest's
`/var/tmp/nico-dual-uplink-backup/seed-and-config.tar` (owner-only directory).
ToR files were staged and passed FRR validation, but then restored from
`/var/tmp/nico-dual-uplink-backup/original.tar` without restarting services.

The exact failed assertion was that DPU media volumes had disappeared after
Redfish ConfigCd EjectMedia. All three requests returned success, but all
three vm-managed media attachments remained. The initial update suspected
ToR staging because the first failure had no diagnostic; that was incorrect.
The instrumented retry localized it to the post-eject volume assertion.
DPU1's Redfish ConfigCd already said Inserted=false and Image=null while vm
reported its attached, BMC-owned media volume. Pinned BMC libvirt reconciliation
skips a media operation when desired JSON equals its cached applied JSON,
which explains how an already-absent frontend state can miss backend drift.
Do not claim the actual BMC-restart origin of this drift was captured.

No media was actually removed, no NIC was attached, and no VM was restarted or
replaced. Comparing the before/after inventories confirms all fourteen names,
IDs, states, disks, config-drive paths, NICs, runtime records and media volumes
are exactly unchanged. The remote stack manifest is byte-identical to its
backup. Evidence/scripts are in Spark
`/home/devtech1/nico/dual-uplink.S40Bgp0t` and local
`/tmp/vmctl1-dual-uplink.zZoTdf54`. No active migration driver remains.

The remaining CLI obstacle is `internal/stack/up.go`'s volume comparison:
resolved YAML volumes are compared against all existing volumes, including
BMC-managed media. `internal/app/stack.go` resolves only declared YAML volumes;
it does not preserve/filter transient media for that comparison. Direct
`vm network attach` is intentionally rejected for stack-owned machines.
Do not edit state, invoke the underlying hypervisor, replace these installed
VMs, or pretend that changing ordinary volume declarations models firmware
media. Request authorization for a narrow vmctl fix that preserves BMC-owned
media during stack reconciliation and still rejects real YAML-volume drift,
with regression coverage, isolated validation and deployment. The earlier
core exception covered boot-once behavior, not this new issue.

Local dual-uplink layout/discovery checks and all five site-renderer tests pass.
Other planned owner/discovery/provisioner migrations remain incomplete; no
image rebuild or native NVUE activation occurred. Tenant networking is still
unproven. Incidental read-only diagnostic errors this attempt: a guessed BMC
IP returned HTTP 404 (subsequent checks used the exact BMC guest's loopback),
and `vm image list --format json` is unsupported (no image action occurred).

### Authorized vmctl stack/media reconciliation fix

The user answered `yes` to fixing, regression-testing and deploying the narrow
vmctl change. This is a separate core authorization from boot-once; it does not
authorize workspace Git or a NICo/BMC source change. Use Git-free snapshots and
GOFLAGS=-buildvcs=false with the module proxy (no direct VCS fallback).

The first-pass implementation changes only stack's volume-intent comparison:
skip existing attachments typed `media`, while still requiring every declared
data volume to match ID, ordering and read-only access. Do not alter attachment
state or pass media through YAML data-volume declarations. Existing lifecycle
start continues to load the machine's actual attachments, so no app, backend,
state/schema, builder or BMC change is needed.

Added `internal/stack/media_test.go`: comparison cases plus real-store stack-up
regressions for idempotence, ARM NIC additions, restart authorization, retained
media ownership/content and data-volume drift with the existing exact diagnostic.
These tests reproduced the original volume rejection before the implementation
and pass after it. Documentation in `docs/virtual-media.md` explains ownership.

The deploy skill launched `vmctl1-stack-media` using the installed matching host
client and `/home/awrenn/.config/vm`, with 8 CPUs/16 GiB RAM. KVM/vsock and doctor
checks passed. Built with `just build` inside a Git-free snapshot and imported
existing Ubuntu/BMC images through the supported image export/import commands;
no parent image was rebuilt. Outer VM cleanup remains mandatory after testing.
Local script/evidence directory: `/tmp/vmctl1-stack-media.CKW2eeYV`.

ARM candidate built in a separate outer-VM snapshot, preserving the amd64
daemon under test. SHA256:
`8134a20119c0988c2cfd0baeea453c1e48dfe2f7dfab326ce90c753779ef37ec`.
Staged, not yet deployed, in Spark
`/home/devtech1/nico/vm-stack-media.eGuhGV4g/vm.candidate`. Deployment preserves
the previous executable, changes only the installed binary, restarts only the
daemon and verifies all fourteen guest IDs/disks/NICs/media/runtime identities.
Source comparison against Spark found only stack/up.go plus the new test and
an unrelated pre-existing missing test fixture; no other linked core source
differs. No workspace Git operation was used.

First real nested-KVM acceptance reached successful idempotent stack up with
media attached, then failed an overly broad snapshot comparison: only live disk
allocation statistics and readiness observations differed. VM runtime records,
identities and attachment intent were unchanged. Its cleanup removed both inner
VMs and owned data/media. Saved evidence under the local `first-attempt/` path.
Corrected the assertion to exclude only those observations, not configuration
or runtime identity. `vmctl1-media-acceptance-2` now tests idempotence, NIC append
plus cold boot/read-back of the exact media bytes and rejection of data-volume
access drift. The broader race suite and this acceptance must finish before
claiming validation; do not deploy merely because the candidate is staged.

Completed: the race suite passed stack (113.7s), app (13.0s), lifecycle (221.3s),
state (269.4s) and media (4.0s). `vmctl1-media-acceptance-2` exited 0: unchanged
stack up kept both guests running with media attached; a declared NIC addition
and KVM cold start preserved the target identity, disk and both volume
attachments; reading the media device inside the guest matched the uploaded
SHA256 exactly. Changing the declared data volume to read-only produced the
existing volume-drift diagnostic without changing either guest. The corrected
assertions exclude only disk-allocation/readiness observations. Test evidence
is retained locally under `passed-acceptance/` in the scratch directory above.

`vmctl1-media-deploy` exited 0. The installed Spark executable and actual
daemon PID 3552068 both match candidate SHA256 8134a20119c0...779ef37ec. The
daemon alone restarted; all fourteen VM IDs, states, disk/config-drive paths,
NICs, media attachments, runtime PIDs/generations/start times were identical
before and after deployment. The previous executable and inventories remain
in `/home/devtech1/nico/vm-stack-media.eGuhGV4g`. The existing boot-once fix is
retained. No BMC, NICo, builder, schema or image-build change was deployed.

Both inner acceptance VMs and their disposable data/media were cleaned through
the CLI. The deploy skill removed the outer `vmctl1-stack-media` VM; the local
host has no remaining VMs. All finite tmux jobs were inspected and cleaned;
logs remain in `/home/awrenn/.local/state/codex-tmux/`. No Git was invoked.

Next networking action: re-stage the approved ToR/DPU dual-uplink files and
apply the NIC-only stack update, preserving the currently mounted media.
DO NOT rerun the old migration's Redfish-eject step: it is unnecessary with
the deployed fix, and the BMC frontend/backend drift is separately recorded.
The live lab still has its original NICs and native rollout holds; tenant
networking has not passed. Native NVUE Git authorization must satisfy the
current-message rule when that later activation is reached.

### Retained dual-uplink migration completed (September 10, 11:47 UTC)

With the deployed stack/media fix, `vmctl1-dual-uplink-absolute` exited 0.
All three DPUs have their real p1 NIC, expected MAC, MTU 9216 and carrier;
the ToR has all six physical ports and the validated six-neighbor FRR config.
All three DPU cluster nodes are Ready. Only the ToR and three DPUs restarted.
All fourteen VM identities, disks, config-drive paths and media attachments
were preserved, and other guest runtimes were unchanged. No media was ejected,
no image was rebuilt, no hold was released, and no native site config rollout
has happened. Native HBN/agent desired counts remain zero; BGP is Idle and
tenant networking remains unproven.

The first current-turn attempt (`vmctl1-dual-uplink-media-fixed`) stopped before
any VM changes because the relative stack path resolved under `/home/devtech1`
instead of the SSH shell's checkout directory. Using the absolute manifest
path fixed the invocation; no additional core change was made. Both jobs were
inspected and cleaned. Durable logs remain in the local codex-tmux state
directory. Remote migration evidence is still in
`/home/devtech1/nico/dual-uplink.S40Bgp0t`, specifically
`before-media-fixed.json` and `after-media-fixed.json`; the retained guest
backups are `/var/tmp/nico-dual-uplink-backup`. The new six-port ToR files are
now live: do not restore the obsolete three-port backup.

Local native-stack checks now require both physical NIC slots on every DPU,
all six ToR links, and established BGP on both p0_if and p1_if. Regression
fixtures reject a missing second NIC, single-uplink BGP and a missing/Idle
secondary ToR peer; native-hbn tests pass after failing before the changes.
The normal-discovery regression now passes: restore exact chart-owned agent
arguments, remove only the example identity volume/mount, preserve native
NVUE Secret references, and validate DPF source-IP discovery separately from
the unrelated PXE example's integration-test mode. Source files are not yet
all deployed or baked into new parent images.

Follow-up live inspection found p1's real netdev up but its existing OVS
Interface still typed dpdk (p0 is system/default). Correct both physical ports
at the virtual-hardware boundary before native service activation; do not
delete p1 in HBN init or revive the old single-port owner patches. Inventory
must come from NICo's supported typed intercept configuration. Existing
rollout holds and enrolled immutable flavors require a controlled migration,
not blind execution of the image-time flavor-replacement script.

### Native owner/discovery source cleanup after NIC migration

The local example now validates NICo's typed inventory rather than patching
generated DPUServiceConfiguration/Deployment/ServiceInterface objects. Checks
require p0/p1, c0pf0, all fourteen c0pf0vf endpoints, correct peer bridges and
patch names, and the native 17-SF HBN workload. HBN initialization no longer
deletes p1. Removed the obsolete single-port owner transform and its unused
HBN network/startup filters; their behavior is superseded by the supported
site configuration and validation, not another post-render transform.

The image-time virtual-hardware flavor now configures both physical ports as
system netdevs, clears stale DPDK options, and preserves userspace OVS. It
creates the fifteen transparent intercept bridges with their native uplink
metadata; only host-link attaches the real host0 wire, and no fake VF netdev
or tenant routing is introduced. A new preflight refuses replacement of any
changed immutable flavor referenced by an enrolled DPU, before mutating any
flavor. Physical-port tests exercise the actual function and reject missing p1
before OVS writes; the enrolled-flavor and peer-bridge regressions pass.
An initial test-fixture JSON default expansion was malformed; correcting the
fixture and making the preflight parse results outside conditional commands
ensures malformed inventory cannot be treated as permission to replace.

`vmctl1-native-network-regressions` passed native-hbn, normal-discovery,
static-dpf-flavor, dpf-owner-topology, host-link-owner and dpf-lifecycle
(including firmware-media Go tests). The five site-renderer tests also passed.
The broader self-hosted-control-plane script then failed its existing BMC
image parity assertion: source.env expects vm9, while the retained stack YAML
still pins vm8. Do not hide this failure or update config-drive environment
and thereby recreate the retained BMCs just to make the assertion pass. Its
new dual-uplink layout assertions passed before reaching that mismatch. The
finished test session was inspected and cleaned; durable log remains under
the local codex-tmux state directory.

Fresh cluster observations: every DPU remains in Node Effect with hold=true.
Native HBN and NICo DPU-agent affinity selects service revisions not yet
assigned to the nodes (desired zero). DHCP/FMDS pods are held at DPF's
invalid-network pod-IPAM gate; events report the intentional missing
invalid-namespace/invalid-network NAD, not an activated installer or NVUE
failure. Do not filter that gate or fabricate service-revision node labels.

None of these source changes has yet activated native NVUE, rewritten the
enrolled flavor or changed the live site ConfigMap. Next live rollout must
first satisfy current-message authorization for NVUE's own container-local
Git operations, then migrate the typed site inventory and hardware-adapted
flavor/OS through the native owners. Parent images require explicit manual
rebuilds, then children; no cache/builder fix is implied. Existing enrolled
flavors must not be force-replaced by the image-construction helper.

The follow-up `vmctl1-native-network-go` session exited 0: all example Go
packages with tests passed (cached), the dual-uplink layout/discovery tests
passed, and changed shell scripts passed syntax checks. Three small CLI
packages report no test files; do not count these as tested behaviors. Both
finite regression jobs are stopped and cleaned, with durable logs retained.
The source sync backup directory on Spark is
`/home/devtech1/nico/native-inventory-source.rXjMrJp9`; syncing the checkout
files is not a live site/flavor rollout or an image rebuild.

### Authorized continuation to two-host networking (September 10)

The current direct message explicitly authorizes the listed native NVUE Git
add, unsigned commit, log and forced revision/apply tags in its container-local
`/var/lib/nvue/config` repository, with no workspace Git or remote changes.
This authorization remains part of this ongoing execution across compaction.
The user requests persistence until the two-host network tests pass. Do not
stop at the next prepared script or falsely count the standalone harness.

Installed Spark client/daemon reverified at SHA256 8134a20119c0...779ef37ec;
both retained-lab locks were free and all old Spark E2E tmux panes are dead.
New local evidence: `/tmp/vmctl1-network-finish.iP5lj5Cr`; remote:
`/home/devtech1/nico/network-finish.5PLTdFaB`.

`vmctl1-finish-dpu-build` exited 0 and was inspected/cleaned. Manually rebuilt
only the changed DPU OS parent using the installed vm CLI with --no-cache,
KVM/host CPU and current example sources, retaining the pinned real Scout.
No Git, BMC, core, builder or full control-plane build ran. Built top hash
2f9d71910f7413ecd32864e508cf9ff2d626ba41c04b5651d9b751dc1b9db987;
flattened export top hash
4cde12c60702042321975ea8723dc6ed8b36d73afa7f94bfb3a47a959501bd93.
Archive: remote `dpu-image.vmi`. New example binaries are in remote `inputs/`.

Created a temporary native admin pod/Secret named `nico-local-network-admin`
in nico-system, using the existing Vault nicoca/nico-cluster role. Certificate
expires 18:13:57 UTC. Remove this pod/Secret when finished. The helper initially
used internal Service port 443 incorrectly; its read-only CLI process PID 6
was explicitly terminated in that pod, the driver exited 143, and its tmux
session was inspected/cleaned. Correct internal API endpoint is
https://nico-api.nico-system.svc.cluster.local:1079. All subsequent commands
override API_URL accordingly and use a 30-second timeout. No provisioning
request was sent by that failed read. Native service-sync confirms three
unassigned hosts in DPUInitializing/WaitingForNetworkConfig.

Publication attempt 1 stopped at a preflight assertion before image/site
changes: the artifact image is used by nico-local-tftp and the PXE artifact
init container, not the nico-pxe API container. Backups exist in the CP guest
`/var/tmp/nico-network-rollout-20260910` (site, deployments, DPF owners, install
metadata). The failed job was inspected/cleaned. Corrected job
`vmctl1-finish-site-rollout-2` publishes the new DPU layer on top of the existing
artifact image (preserving host/iPXE artifacts), switches only matching
artifact-container image references, and adds the approved native site
inventory/chart defaults before selecting the new BFB and restarting NICo API.
Do not assume this job has succeeded until its log/status are checked.

The PXE publication succeeded. API rollout's 180s wait expired before its
240s termination grace period; the replacement API then became Ready with
the new configuration. No second restart was needed. New BFB:
bf-bundle-d6c158cb2ad78e426162900491ca8543da9ccdc971953fe87f51974429b020d2;
new native flavor: carbide-dpu-flavor-114b4ecd1c4492db.

Live flavor migration exposed missing dependency preflight: zero enrolled
DPU references is insufficient. The webhook also checks DPUSet references,
and DPUDeployment adds its own dependency finalizer. Initial replacement
was rejected without deletion. A maintenance attempt used spec.paused at
the wrong level (correct DPF setting is spec.overrides.paused); Kubernetes
pruned it, and the operator restored the scaled controller. That attempt
then waited on the legitimate DPUDeployment finalizer. Do not repeat it.
Changing the owning DPUDeployment's future OnDelete flavor reference to
the already-installed old flavor let native DPF release its own finalizer.
The waiting replacement then completed and verified the hardware script;
the desired new flavor reference is being restored. No enrolled flavor,
DPU status, hold, service revision label, VM or disk was rewritten. All
controllers are running. Record a source regression for dependency-aware
image-time flavor setup; do not bypass admission/finalizers or revive the
incorrect pause/scale workaround.

The desired flavor reference was restored and native DPF OnDelete replaced
only DPU 1's CR. NICo `dpf service-sync release --machine-id` accepted the
unassigned first host; DPF transferred/installed the new BFB, rebooted its
existing VM at 12:33:52 UTC, and ran the source OVS script. The OS hbn-ip
SHA256 matches the newly built input exactly (9c6c901cfc50...4ac4334a).
Both p0/p1 are real/up, SF inventory now has 63 entries, and native DHCP/FMDS
are Ready on DPU 1. This is not yet tenant connectivity or HBN readiness.

`vmctl1-finish-native-services` failed on a real example renderer bug:
strategic merge keys volumeMounts by mountPath, not name. The cleanup entry
used only name and failed even when no old mount existed. Corrected the
source to derive mountPath-qualified removals from the actual legacy mounts,
or emit an empty list when absent. Expanded normal-discovery tests for both
cases failed before the fix and pass afterward. The corrected script is
synced and running as vmctl1-finish-native-services-2. No NICo source patch.

Static flavor preflight now also rejects DPUSet and DPUDeployment references
before any replacement; its new regression failed before the fix and passes
afterward. Image-time configuration must run before these dependencies exist,
or use an explicit owner-level maintenance migration; the image helper must
not silently scale controllers or strip finalizers. The retained-lab repair
does not justify force-replacing a referenced flavor in a future build.

Further live blockers and corrections:

- The retained HBN DPUServiceConfiguration had a stale example resources
  override requesting 16 SFs; NICo's native template correctly requested 17.
  The overlay won, and Multus failed with `deviceID is not set` on the
  seventeenth interface. Removed only that obsolete resources object from the
  configuration owner (backed up first). Native DPF generated HBN revision
  doca-hbn-lccvx with 17 SFs. No interface/gate was removed.
- The example's HBN DaemonSet selector incorrectly rejected DPF's standard
  invalid-network readiness gate. It now ignores that exact sentinel for
  selection while preserving the entire annotation. New gate regression
  failed before the fix and passes afterward. Topology validation now reads
  the actual native ServiceTemplate SF count and accepts configuration
  resources being absent; stale 16-SF overrides remain rejected. Its
  regression likewise failed before and passes after the correction.
- Native HBN became Ready on DPU 1 (all 17 interfaces, current hbn-ip), and
  DPF reported DPU 1 Ready. DPU 2 was normally recreated/released through
  DPF/NICo, using the same image/flavor; its current DPU UID is
  ad44ce82-9016-4bb7-b70a-16e150707ba2. No host connectivity yet.
- HBN revision changes generate a new agent revision. Reapplied the source
  host-network/token settings to the new agent revision mckds after the old
  st5fq drained. Both agents then reached 2/2 Running.
- Native discovery exposed the retained agent image's OLD flint shim: it
  reported OOB MAC ...:03 as the factory/host MAC, causing NICo's correct
  Underlay-vs-Admin segment mismatch rejection. The current example flint
  source already reads host MST firmware state (...:02), and the native init
  container already mounts /dev. Built/tested that binary explicitly and
  published only its OCI layer atop the retained agent image, retaining all
  real NICo binary layers and entrypoint. Binary SHA256:
  5a4168ab3a82afb5d5f1f66c4b6521529ac328b62daedeb5c0980c05e2d191ca.
  Image tag: nico-local-flint-5a4168ab3a82afb5. Job vmctl1-finish-flint-image
  passed and was cleaned. vmctl1-finish-flint-rollout is applying the matching
  site and service-template choice. This manually updates the changed
  example parent layer; it is not a core source/cache/builder modification.
- Still open: native NVUE explicitly starts nl2doca through nl2doca-reload,
  despite autostart=false. A real nl2docad process is running, not a fake
  healthy wrapper. The software-mode test currently requires STOPPED; inspect
  a proper hardware-boundary disable for the explicit reload path before
  claiming that gate. Current ToR BGP peers are still Idle because agents
  have not yet completed discovery/configuration.

2026-09-10 13:00–13:16 UTC retained-network continuation:

- The flint layer rollout completed. Native discovery now reports the correct
  factory MAC (...:02); both real agents registered normally without identity
  overrides or insecure discovery.
- The legacy agent hostNetwork override was incompatible with native Argo
  reconciliation: Argo restored the chart's ClusterFirst DNS policy, which
  falls back to host DNS for host-networked pods. Removed host networking;
  normal Flannel pods use 10.96.0.10 and preserve source-attributable discovery
  through Flannel's native outbound NAT. Native HBN/DHCP/FMDS Services retain
  internalTrafficPolicy: Local. Agent source now restores chart networking
  and no longer attempts to disable Application selfHeal. The regression
  failed before the source correction and passes afterward.
- This exposed Flannel's own reverted DaemonSet command. All three nodes
  advertised duplicate 10.0.2.15 VXLAN endpoints (their private QEMU NAT
  adapters), breaking inter-node DNS. Configured args through the native
  flannel DPUService's spec.helmChart.values.flannel.flannel.args instead.
  DPF/Argo rendered --iface=oob_net0, and node advertisements became
  192.168.50.8/.9/.10. No controller was paused. Added image-time configuration
  to provision-lab.sh and repaired the runtime helper; new dpf-flannel owner
  regression fails on the old helper and passes with the fix.
- Captures at HBN and ToR proved the next BGP blocker: HBN-originated TCP
  frames arrived at the ToR with partial/invalid checksums. ToR TcpInErrs and
  TcpInCsumErrors both reached 854; reverse-direction frames were correct.
  Disabling tx checksum offload on modeled SF endpoints immediately brought
  both DPU 2 native FRR uplinks to Established. Applied the same to DPU 1
  and all 17 HBN SF endpoints on each DPU. No BGP/routing configuration changed.
  The mlnx-sf source now disables tx checksum offload on both veth ends before
  activation. Creation/restoration regressions failed before the fix and pass
  afterward; a failure-path test checks the wrapped cause and exact diagnostic.
- Both agents passed network configuration and NICo advanced the first two
  hosts to HostInitializing/WaitingForLockdown. This is NOT yet host-to-host
  connectivity. DPU 2's agent was restarted once after DNS recovery to retry
  native external FMDS selection; DPU 1 already logged external FMDS updates.
- Job vmctl1-finish-sf-checksums installs the source-built mlnx-sf into the
  retained first two DPU OSes, backing up their original binary, so normal
  subsequent boot-time SF restoration retains the fix. Check job status/log
  before assuming completion. No parent image rebuild in this substep;
  future clean E2E must explicitly rebuild the changed DPU image input.

2026-09-10 13:16–13:35 UTC retained-network continuation:

- The SF checksum installation job passed and was inspected/cleaned. Both
  retained DPU OSes now have source-built /sbin/mlnx-sf with SHA256
  f5102a535d06bb489ef3718b3e5738fac1f96c977223404f93902036ff7b5081.
  Native ToR FRR has four Established sessions (both uplinks on DPUs 1/2),
  each receiving a prefix. This is not yet tenant HTTP/MTU success.
- Native NVUE 1.7 returns a pending revision with warning `config apply
  executed with no config diff` for identical configuration; NICo expects
  applied and times out after 45 seconds. Revision 3 is actually applied;
  later no-diff revisions do not undo its working routes. No fake apply
  state, NVUE source patch, or Git tag workaround was made. Keep this native
  contract mismatch visible while testing real tenant configuration changes.
- BMC power calls intermittently reported unauthorized peers, but direct
  vm-bmc-virsh domstate calls in their containers succeeded repeatedly with
  correct CIDs, bindings, binaries, and one daemon. Root cause remains
  unproven. Supported unchanged `vm stack up` reconciliation preserved all
  14 IDs, disks, media and runtime identities. Two preflight attempts failed
  before mutation (vm ps JSON object shape; then missing architecture env);
  the corrected job passed and all three jobs were inspected/cleaned.
- Host 2 had a timed-out pending shutdown, which caused unrelated vm reads
  to report its failure during global reconciliation. Supported vm kill
  completed that shutdown; NICo's queued restart then started it. A subsequent
  vm start was correctly rejected as already Running and was not repeated.
- Exact NICo ARM iPXE successfully selected Scout through the boot API.
  Scout's loader then could not resolve carbide-static-pxe.forge: the lab
  host lease omitted DHCP option 6. The real Unbound VIP 192.168.49.206
  resolves that name to 192.168.49.201. Added this existing site resolver to
  offers, ACKs and renewals, wired its environment through the example relay
  Deployment, and validated firmware/iPXE/Scout renewal regressions (failed
  before, passed after). Missing/invalid resolver tests and host-PXE workflow
  also pass. No timed installer fallback or lifecycle bypass was added.
- vmctl1-finish-relay-dns passed and was inspected/cleaned. Installed relay
  SHA256 36126c2bfa10660f6a6cc8a43f008771bfef0b759144a226ace99a55f8a0ac40;
  original binary/Deployment saved in /var/tmp/nico-network-rollout-20260910
  inside the CP. Source files synced to Spark. Future image builds must
  explicitly rebuild this changed lab parent; no implicit parent invalidation.
  Retrying only the existing hosts with vm restart --force after this rollout.
  Scout download success and two-host connectivity remain to be verified.

2026-09-10 13:35–13:44 UTC:

- Both hosts have now downloaded Scout, registered through native discovery,
  completed BIOS/lockdown/validation, and reached NICo Ready. Current host IDs:
  host 1 fm100hsncqc4717s5j3hknpl7qav7emj4ssokkuggdpjvufh18hsoajs02g;
  host 2 fm100hsf3f24c5153ngsbrhapeq41hvne28d7n2h12dnpab5bgr7e5u9kf0.
  The former fm100ps IDs were predicted identities, normally replaced during
  Scout discovery. DPU identities did not change. DHCP DNS fix is live-validated.
- A direct host-2 restart consumed an already-used one-shot PXE override and
  entered the EFI shell. Re-armed Once/Pxe through its real Redfish interface,
  then requested ForceRestart. Exact native iPXE/boot API/Scout flow succeeded.
  Host-1 restart stalled on prior cleanup: stopped that exact client; bounded
  vm kill and BMC shim ForceOff calls also exceeded their caller deadlines.
  Native background recovery nevertheless proceeded at 13:37–13:38, followed
  by NICo's own BIOS and lockdown restarts. Do not label these timed-out calls
  synchronous successes, or mistake subsequent native restarts for duplicate
  E2E drivers. No direct process/hypervisor/state-database workaround was used.
- Read-only source inspection found recovery/error-reporting papercuts:
  app machine transitions reconcile before reaching force-stop, and BMC
  identity inspection can report a valid binding as unauthorized when that
  reconciliation fails. No new core change was made. The lab recovered using
  supported paths, but these errors remain worth a separately scoped fix.
- The normal REST inventory appeared after discovery (not immediately), with
  Initializing status lagging the native Ready state. No inventory/status
  writes were made. Third host remains predicted/unready and unchanged.
- The tenant helper now supports explicit NICO_LOCAL_VERIFY_UNALLOCATED_HOST=false
  for the requested two-host run; the default remains true and still requires
  the third-host isolation precondition. New REST-boundary regression failed
  before, passes after, and checks invalid values and the unchanged default.
  Two-host output explicitly says third-host isolation was not checked.
  Source is synced; vmctl1-finish-tenant-pair is the only tenant allocation
  driver. The read-only readiness monitor was stopped after both became Ready.
  Check the allocation job logs before claiming either installation or traffic.

2026-09-10 13:44–14:07 UTC:

- Host 1 reached native Assigned/Ready and NICo selected its tenant image.
  The example installer rejected the valid boot command because image_disk
  was omitted. The pinned native imager permits omission. The example's
  single boot-disk model now defaults to its /dev/sda identity (virtio /dev/vda),
  still rejects explicit unsupported/empty disks, and still requires URL/SHA.
  Omission regression failed before and passes after. In the retained imager,
  verified writable vda=20 GiB and read-only vdb=configdrive, replaced only the
  example installer binary, and restarted the failed disk-imaging service.
  It verified the selected image, reported identical written data and healthy
  partition tables, then rebooted into the installed Ubuntu tenant OS at 13:55.
  Installer SHA256 ad6531b32608de57127ecda69d245f22afdbe109a88abbc54aafa6395fe9d35e.
  Temporary PXE publication: blobs/internal/lab-debug/nico-local-host-firmware-installer.
  Keep it for host 2 recovery, remove after testing. The embedded EFI parent
  has NOT been rebuilt; manually rebuild that parent before a clean E2E.
- Host 1 has admin access but no tenant DHCP lease, so real FMDS/cloud-init
  and tenant BGP cannot initialize. The allocation driver timed out after
  900 seconds with REST Provisioning, exited code 1, and was inspected/cleaned.
  Host 2 was not allocated by that serial helper; no duplicate driver launched.
- Native DHCP configuration already contains 10.123.0.1/31, gateway10.123.0.0.
  DPF ServiceInterfaces and ServiceChains are not Ready: p-host and all p-vf
  patch ports fail OVSDB creation. DPF AddPort uses these configured names as
  named UUIDs. Two explicitly aborted OVSDB transactions proved that hyphenated
  ifacep-host is a syntax error, while ifacephost parses and reaches the abort.
  No probe objects were committed. Fixed the site-owned names to phost/pvf0–13,
  matching bridge metadata/validation/docs; no DPF or NICo source patch.
  New identifier regression failed before and passes after, along with the
  site-config, host-link-owner and static-DPF-flavor workflows. Source synced.
  vmctl1-finish-intercept-names rolls only the NICo API to load the updated
  ConfigMap, preserving all existing BFB/flavor/service settings and saving
  site-config.before-intercept-names.json in the CP rollout backup directory.
  Verify native reconciliation and actual traffic before calling this fixed.
- Console debug papercut: uppercase command input was dropped by the VM
  console in this session. Lowercase/long-option commands worked. No core
  modification was made; installed tenant OS is now accessible with vm shell.
- A tenant-wire capture also showed DHCP Discover from the DPU host0 MAC.
  Its renamed virtio interface was still matched through an alternative name
  by the base image's wildcard DHCP network file. Added an earlier host0-only
  networkd file disabling DHCP, link-local addresses and RA (transparent L2,
  MTU1500). Live applied on DPUs 1/2: networkctl now selects that file and
  both host0 interfaces are UP without any IP address. New image-wiring/config
  regression failed before and passes after. No tenant static IP was assigned.
- The API rollout observer's 180-second timeout was shorter than the native
  pod's 240-second shutdown grace. It exited while the old pod was terminating;
  continue inspecting that same rollout, do not launch another restart.

2026-09-10 14:09–14:28 UTC retained-network evidence and migration blocker:

- The existing API rollout completed at 14:09:34. Native ServiceInterfaces and
  ServiceChains became Ready after the phost/pvf correction. This proved the
  OVSDB identifier fix, but did NOT complete the required flavor migration.
- A packet capture then localized the remaining tenant DHCP loss: offers from
  the already-running DHCP SF veth carried an invalid UDP checksum. The earlier
  live checksum repair covered HBN endpoints, not the DHCP/FMDS endpoints.
  Disabled TX checksum offload on those existing service endpoints on DPUs 1/2,
  and on all 93 root-namespace SF endpoints/representors per DPU. The installed
  source-built mlnx-sf already applies this hardware-boundary setting when
  creating/restoring SFs. Host 1 acquired 10.123.0.1/31 at 14:13:31 and established
  real FRR BGP to its HBN peer 10.123.0.0. Metadata on port 80 returns its actual
  instance ID. No static tenant lease, fake route, or installer fallback.
- Rechecked at 14:27: host 1 retains the lease, default via its DPU, and an
  Established BGP session. It advertises one prefix and receives none; host 2
  is not allocated yet. This is NOT two-host HTTP or MTU acceptance.
- Native generated cloud-init phone-home uses port 7777, while the running FMDS
  listens only on port 80. The pinned native FMDS binary/chart supports
  compatibilityRestAddress. Added 0.0.0.0:7777 through site-owned extra Helm
  values, preserving default port 80; also saved it in the live site ConfigMap
  and owning carbide-fmds DPUServiceConfiguration. The new regression failed
  before the fix and passes; all seven site-renderer tests and the host0-only
  network-file regression passed again during this continuation.
- New FMDS revision carbide-fmds-64cmt is Argo Healthy/Synced with ZERO selected
  pods. Old revision dvfsd still serves traffic. Port 7777 remains refused.
  No cloud-init clean or guest reboot was performed: attempted commands were
  guarded by the failed port check. Existing cloud-init status is degraded done
  with DataSourceNone from its earlier metadata timeout.
- Root rollout blocker: changing intercept patch names produced desired flavor
  carbide-dpu-flavor-98050349e02eda9d, while enrolled DPUs 1/2 still reference
  carbide-dpu-flavor-114b4ecd1c4492db. Their DPUSet is OnDelete and neither was
  replaced. Native service-sync holds since 14:18 prevent the service transition.
  The previous live identifier correction omitted the controlled re-ingestion
  required by the already-recorded intercept-inventory migration boundary.
  Do not hide that omission by relabeling nodes, rewriting installed flavor
  identity/status, disabling node effects, or patching generated DaemonSets.
- Read-only pinned source confirms native service-sync release defers a DPU
  whose flavor/BFB differs from its owning DPUDeployment. No release was tried.
  The new desired flavor still contains physical DPDK/GRUB settings: it must
  receive the existing example's validated virtual-hardware adaptation before
  any reprovision. Preserve PF/VF inventory and both physical modeled uplinks.
- Inspected pending agent revision carbide-dpu-agent-9x78t versus live 8mxrl:
  Helm values differ only in the FMDS service name (dvfsd -> 64cmt). The validated
  nico-local-flint-5a4168ab3a82afb5 image and mounted site-CA settings remain.
  Also verify generated pod-network/shim mounts before releasing maintenance.
- Stopped the exact remote allocation waiter PID 375909; its tmux job
  vmctl1-finish-tenant-pair-resume exited 143, not success. It reused the existing
  VPC/prefix/host-1 instance and never allocated host 2. Inspect/clean its session
  and confirm the remote driver lock is free before the next mutation driver.
  All fourteen lab VMs/disks remain retained; no new test or reprovision began.
- Current direct message is only "continue", so the current Git rule does not
  authorize native NVUE Git actions by inheritance. No Git was invoked during
  these checks. Read HEAD files only: NVUE's /var/lib/nvue/config store currently
  names branch applied on DPU 1 and branch 62 on DPU 2. Native revision creation,
  apply, and tenant-2 activation require fresh authorization for their internal
  Git operations; this is not workspace Git or permission to push anywhere.

Next retained-lab sequence, after resolving that authorization: prepare the
desired flavor's existing hardware adaptation, explicitly rebuild any changed
parent image before its descendants (Docker semantics), then perform controlled
ServiceInterface cleanup/re-ingestion on only DPUs 1/2. Use native service-sync
release with the exact assigned instance ID for host 1 and exact unassigned host
ID for host 2; preserve native deferrals. Validate new FMDS port 7777 before
rerunning host-1 cloud-init, then allocate/install host 2 through NICo. The old
embedded host installer still needs its validated example-binary fix. Finish
bidirectional HTTP/1500-byte DF ping and native EVPN route checks; do not claim
third-host isolation or the unresolved nl2doca reload behavior passed.

2026-09-10 14:30 onward — authorized retained-DPU migration:

- The user's current `authorized` reply permits the requested native NVUE
  add/unsigned-commit/log/branch/checkout/revision-and-apply-tag operations in
  /var/lib/nvue/config on DPUs 1/2 only. No workspace Git, remote updates, or
  secret access is included. Reverified Spark's installed client against the
  running daemon: SHA256 8134a20119c0988c2cfd0baeea453c1e48dfe2f7dfab326ce90c753779ef37ec.
  Both old driver locks were free and all fourteen VMs running before starting.
- `vmctl1-reingest-build-dpu` passed: explicitly rebuilt only the changed
  example DPU OS using its unchanged library/dpu parent. Four Go shim packages
  and the host-port regression passed first. Export SHA256:
  da87eed04845ca8d3993aded1b49994003553ad1ba23186fd23c7572266f0fa1.
  Stage: Spark /home/devtech1/nico/network-finish.5PLTdFaB/reingest-20260910.
  Its build/exports ran through the installed vm, with Go VCS stamping disabled.
- `vmctl1-reingest-prepare-flavor` passed without pausing controllers: created
  an unassigned adapted staging flavor, pointed the owning OnDelete deployment
  at it, waited for DPUSet dependency cleanup, then replaced only the unassigned
  future flavor 98050349e02eda9d with the existing virtual-hardware OVS/GRUB
  adaptation. Restored its owning deployment and removed the staging flavor.
  All enrolled DPU names, UIDs, BFBs and flavor references were unchanged.
  Original future-flavor JSON and migration evidence are recoverable under
  /var/tmp/nico-network-rollout-20260910/reingest inside the control plane.
  Both completed job sessions were inspected and cleaned; logs remain.
- `vmctl1-reingest-publish` is the only mutation driver now. It appends the
  rebuilt DPU image to the existing PXE artifact image, preserving host images,
  and uses the supported site BFB setting. PXE rollout passed; NICo's API is
  restarting with a 360-second observer covering its 240-second shutdown grace.
  No DPU replacement has started yet. Migrate unassigned DPU 2 first, then DPU 1.
- Fixed a verification bug independently reproduced from the live address
  shape: HBN's host interface has both tenant /31 and metadata /30 addresses
  with global scope. Select exactly one address by the configured tenant prefix
  instead of handing both lines to ipaddress. The new regression failed before
  the helper existed and passes after; it rejects missing/ambiguous matches.
  Native-HBN workflow and verifier syntax pass. This is not traffic acceptance.

2026-09-10 14:46–15:06 UTC — DPU 2 installer selection correction:

- Publication completed: BFB 30075d8bb95f11fd8fe065f86b4bd5438e89e19e10432b62de7323a2329d8ff1
  and adapted flavor 98050349e02eda9d are the owning OnDelete deployment's
  desired inputs. New FMDS md59l retains compatibility port 7777; new agent
  ptrzk retains the validated flint image, CA mounts and service values.
- The first DPU-2 migration preflight failed on an incorrect DPUSet bfb field
  shape before any deletion. Corrected the scratch helper to bfb.name, then
  recreated only DPU 2 through native deletion/reconciliation. Native release
  reported not pending, no deferred/failed releases. New CR UID:
  0617eb80-8ea7-4def-9125-66b910b978d9. Evidence directory on control plane:
  /var/tmp/nico-network-rollout-20260910/reingest/dpu2.8YCzjRA9.
- The proxy inserted new bf.cfg media and reset the DPU, but the old OS booted.
  Its hardware-init service failed before cloud-init-local, blocking network
  stage and SSH. Several DPU-2-only console/firmware-menu restart attempts
  reproduced that stall; no GRUB edits or debug kernel arguments were applied.
  The 15-minute observer timed out, exited 1, was inspected and cleaned.
  This was NOT proof of installation despite native OSInstalled=True: the
  proxy immediately reports task completion after media insertion/reset.
- Root omission: bmc-proxy never selected the modeled DPU installer on an
  already-installed disk. firmware-media only applies bf.cfg; it cannot write
  the running root disk. Added a one-shot Redfish PXE selection between media
  insertion and reset, leaving persistent boot order unchanged. Regression
  failed before and passes after; a failed boot selection must not reset or
  mark the task complete. No NICo/DPF core changes or host boot-API bypass.
- Live recovery used exactly that Redfish PATCH plus ForceRestart on DPU 2.
  Console proved DHCP 192.168.50.9 and NBP aarch64/dpu-qcow-imager.efi, followed
  by the installed OS. Both installed shim hashes now match the rebuilt image
  (mlnx-sf ebe2e9ae..., hardware-init 88b655e3...), hardware-init succeeds,
  SSH is available, and native DPF progressed to Node Effect Removal.
  Bootstrap logged registry 404s but continued to cluster join; inspect their
  context, do not call them the current blocker without evidence.
- DPU 1 and all host disks remain untouched by this migration. Fourteen lab
  VMs retained. Two-host HTTP/DF-MTU/EVPN acceptance is still outstanding.
  The proxy task-completion semantics remain a separate observability debt:
  media delivery/reset is not verified disk-write completion.

2026-09-10 15:10–15:25 UTC — both DPUs re-ingested, native software mode:

- DPU 2 reached native Ready after the stock LLDP sidecar's read-only host
  /run mount exposed the previously recorded missing projected-token mountpoint.
  Creating only /run/secrets/kubernetes.io/serviceaccount let kubelet start
  the unmodified sidecar with its normal token. The directory on the host stays
  empty. Added a tmpfiles rule to the example DPU image and an idempotent,
  empty-directory regression. Installed the rule live on DPUs 1/2; no chart
  token suppression, runtime credential copy, or NICo source change.
- DPU 1 migration completed successfully via corrected proxy @1, with native
  assigned-instance maintenance release (1 released, 0 deferred/failed).
  DPU 1 selected PXE automatically, booted the rebuilt OS, joined the cluster,
  and reached Ready around 15:16. Job vmctl1-reingest-dpu1 exited 0 and was
  inspected/cleaned. Evidence: reingest/dpu1.XokrfbwO on the control plane.
  Proxy binary SHA c7afb8542ce31addf2a93e4e5091a44a866a3d95ad3b6300f45f270188bb01f4;
  prior binary retained in reingest/proxy.YYa39UJZ. Proxy @2 still runs its
  original process to preserve its in-memory install task/media; the on-disk
  binary is updated for its next controlled restart.
- Native HBN on both DPUs establishes both physical modeled uplink BGP/EVPN
  sessions. Host 1 retained DHCP and re-established its tenant BGP adjacency.
  FMDS ports 80 and 7777 both returned its exact instance ID at 15:17 and 15:18.
  An attempted guarded cloud-init clean/reboot exited on a metadata timeout
  during convergence BEFORE modifying the cache or rebooting. Do not report
  this reboot as performed. Native REST remains Provisioning pending phone-home.
- Autostart=false alone did not keep nl2doca stopped: NVUE runs the physical
  reload helper, which explicitly starts it. Changed the example Supervisor
  reload program to the native, idempotent supervisorctl stop nl2doca operation.
  The regression failed before and passes after. DPU 1's new HBN consumes that
  config; DPU 2's HBN-only pod was recreated to consume it as well. No VM/disk
  replaced for this configuration change. Native Supervisor stop returned 0
  both when running and already stopped; status STOPPED returns 3.
- Stopping nl2doca exposed a real ACL apply failure: native cl-acltool tried
  /cumulus/nl2docad/ctrl/acl/resync. Do not fabricate that file or accept failed
  NVUE revisions as applied. The pinned native tool explicitly supports
  qemu,bluefield via platform-detect and then performs real kernel ACL installs
  without hardware synchronization. Its detector currently returns mlnx,bluefield
  because the modeled BlueField board identity overrides its QEMU detection.
  Added src/platform-detect as a narrow Go hardware-identity shim returning the
  exact native qemu,bluefield identity. No native script source patch; tests
  cover identity, unsupported arguments, output errors, and HBN mount wiring.
  Build-input and example image wiring included. Live validation is in progress.
- There are 50 current Ready ServiceInterfaces on DPU 2 plus 16 already-deleting
  obsolete PF/VF interfaces from 12:43, stuck on native finalizers. They are not
  the current network attachment inventory; no finalizers were stripped. Keep
  this cleanup debt distinct from current traffic acceptance.
- All example Go packages and native-HBN tests passed locally. Both rebuilt
  DPUs need live additions (tmpfiles/platform-detect) carried into the NEXT
  explicit image rebuild; the already-published BFB is not magically refreshed.
  The root BMC/control-plane and embedded host-imager parents also require
  explicit rebuilds before a clean E2E. No builder/core cache changes.

2026-09-10 15:25–16:00 UTC — retained two-host networking passes:

- Native qemu,bluefield platform detection made cl-acltool install the real
  kernel rules without nonexistent nl2doca hardware synchronization. Both
  agents applied their native configurations successfully. Once FMDS responded
  correctly, host 1 completed a guarded cloud-init cache clean/normal reboot,
  phone-home returned 200, and REST reached Ready around 15:27. Host 2 instance
  d573cc9e-165e-4673-ae27-d176f4adc343 was allocated via the real tenant API.
- Host 2 selected NICo's ARM iPXE/imager flow but hit the already-known stale
  embedded installer missing-image_disk bug. Replaced only the example firmware
  installer binary in that running imager, using the validated SHA ad6531b3...
  publication. Disk imaging verified identical images and GPT, then rebooted
  normally around 15:31. Host 2 phone-home returned 200 and REST became Ready.
  No new qcow/manual disk/boot API bypass. Rebuild the embedded host-imager parent
  explicitly before a clean E2E; this live repair does not update that artifact.
- Native FRR's generated config included the L3-VNI, but running zebra did not.
  Audit logs proved bgpd/staticd/bfdd shutdown signals were denied with peer
  `runc`; the prior example AppArmor rule permitted only `unconfined`. Added
  targeted receive permission for both labels, retaining the executable profiles
  and all other AppArmor policy. Native supervised FRR restart then produced
  L3-VNI 62065 Up on both DPUs and the remote /31 BGP routes. Regression included.
- Initial full-size ping still failed. Bounded tcpdump showed small ping passing
  through HBN -> native VXLAN -> ToR -> HBN -> host and back, but full-size packets
  stopped after source encapsulation. The capture timeout itself could not signal
  the tcpdump AppArmor profile (same runc peer issue); stopped exactly tcpdump PIDs
  94547 and 101927 from their DPU host namespaces, verified exit, cleaned the
  finished session. No tcpdump profile relaxation was added.
- Root MTU configuration: NICo's DPF SDK renders service_mtu=None, defaulted to
  1500 by DPF. The pod IPAM injector sets cni-args.mtu=1500, overriding NAD mtu=9000.
  Upstream OVS CNI sets both endpoint/representor accordingly. Native HBN later
  raises its endpoint, leaving the system/veth representor at 1500. This is NOT
  fixed by larger physical uplinks or by setting the veth creation MTU alone.
  Temporarily raised only four validated uplink representors to 9000; both hosts
  immediately passed 1500-byte DF ping, 3/3 each. Backups in each DPU's
  /var/tmp/nico-uplink-mtu.{CNF7jVuQ,3kMef2r7} (one directory per respective DPU).
- vmctl1-pair-traffic EXIT 0: host 1 -> host 2 HTTP body nico-local-dpf-host-2;
  host 2 -> host 1 body nico-local-dpf-host-1. Both directions repeated 1500-byte
  DF ping, 3 sent/3 received/0% loss. Tenant routes used enp0s4, sources .1/.3,
  and their /31 DPU gateways .0/.2. Both temporary HTTP units stopped; finished
  tmux session cleaned, durable log retained at
  /home/awrenn/.local/state/codex-tmux/vmctl1-pair-traffic.log.
- Added configure-hbn-uplink-mtu.sh and a narrow JSON-patch renderer targeting
  only the owning deployment's p0/p1 serviceMTU=9000. Preserves every tenant
  chain, interface inventory, BFB/flavor, and native maintenance policy. Regression
  fails without the renderer, passes afterward, checks exact patch, idempotence,
  resourceVersion concurrency guard, malformed topology, and owner-only writes.
  No NICo/DPF source patches, new CNI behavior, static routes, or synthetic tunnel.
  NICo's startup renderer still omits this value; configuration must be reapplied
  after owner recreation until upstream exposes it. No core change authorized.
- Removed obsolete example automountServiceAccountToken=false override: restore
  the chart-owned setting, with normal projection supported by empty tmpfiles
  mountpoint. The normal-discovery regression failed before and passed afterward.
- All example Go packages, native-HBN, full DPF lifecycle, LLDP mountpoint,
  native owner-topology and uplink-MTU workflows passed in
  vmctl1-example-regressions (exit 0). Log retained; no Git invoked.
- Persistence rollout vmctl1-persist-pair-network is IN PROGRESS: mounted the
  existing platform-detect hardware binary read-only through the existing HBN
  template adapter and patched only owning uplink MTUs. Both current HBN pods
  may be replaced by reconciliation; no VM/disk replacement or full E2E start.
  Evidence: control plane /var/tmp/nico-network-rollout-20260910/reingest/network.mhQQLcLf.
  Repeat pair traffic after this rollout before final handoff. Preserve all 14 VMs.
  Do not claim third-host isolation, security-group enforcement, or clean-build
  reproducibility. Explicit image-parent rebuilds remain required (Docker semantics).

2026-09-10 — post-reconciliation acceptance:

- vmctl1-persist-pair-network exited 0. Native service-sync released each exact
  assigned instance (1 released, 0 deferred/failed each). DPF replaced the HBN
  pods with j7rqj (DPU 1) and jd57r (DPU 2). Both new pods received cni-args.mtu
  9000 for p0_if/p1_if from the owning service chains. Their platform-detect
  binary is a read-only mount, returns qemu,bluefield, and nl2doca is STOPPED.
  Both L3-VNIs became Up and the opposite /31 was installed with proto bgp
  without another manual FRR restart or representor adjustment.
- vmctl1-pair-traffic-persisted exited 0: HTTP both ways returned the expected
  peer identity; both full-size DF ping tests returned 3/3 with 0% loss after
  pod replacement. Log:
  /home/awrenn/.local/state/codex-tmux/vmctl1-pair-traffic-persisted.log.
  Finished session inspected/cleaned. All four ToR adjacencies for DPUs 1/2
  were Established in both IPv4 unicast and EVPN. Both native DPU CRs and both
  tenant REST instances were Ready. HBN Argo selfHeal=true and status=Synced.
- A follow-up REST diagnostic initially passed UUIDs where the scratch helper
  expected resource paths, producing two 404s. Corrected the read to `instance`;
  both Ready states and tenant IPs were returned. This was a diagnostic invocation
  error, not a tenant/API lifecycle failure.
- The requested retained two-host network acceptance is now PASS. Do not infer
  fresh-build/third-host/ACL acceptance. The source fixes and regression tests
  are in the local example and synced to Spark's retained source staging tree;
  no workspace Git operations, commits, or pushes were performed.
- Remaining clean-replay work: explicitly rebuild changed image parents before
  descendants (including BMC/control-plane, DPU OS, and embedded host imager),
  then validate the full owner journey and third-host isolation. The still-running
  BMC proxy @2 retains its old process/task state although the on-disk binary is
  updated; use a controlled restart before another DPU-2 install. Keep obsolete
  deleting ServiceInterface finalizers and dispatch-vs-install task completion
  as separate debts; neither was silently patched around for this traffic pass.

### Configuration ownership follow-up — September 10, 2026

Local implementation only; these changes have NOT been deployed to Spark:

- Removed the HBN adapter's Argo Application lookup/self-heal disabling path.
  It now uses a resource-version-guarded strategic merge with field manager
  `nico-local-hardware`, containing only the example hardware volumes/mounts,
  preparation container, probes, and hostPID. It no longer replaces a snapshot
  of the entire PodTemplateSpec. Native images, arguments, resource requests,
  affinity, network annotations, and the native sidecar are not in the patch.
- Added `dpu/native-hbn-hardware-patch.jq` and the explicit
  `tests/hbn-reconciliation/test.sh` workflow. The regression failed against the
  old Argo pause and passes with the new implementation. It rejects all Argo
  writes and verifies the narrow payload and resource-version guard. The DPF
  lifecycle workflow now runs this test and rejects the old self-heal path.
- This removes the local pause and snapshot overwrite, not every post-render
  dependency: the stock HBN 3.4.0 chart does not expose all required hardware
  mounts/hostPID. The adapter still must run for a newly generated DaemonSet
  revision. Fresh-render, live reconciliation, and reboot acceptance for this
  change have not been performed. Existing live selfHeal=true/Synced evidence
  predates this change and is not a substitute for those tests.
- `vmctl1-owner-regressions` exited 0: all example Go packages, native-HBN,
  DPF lifecycle (including the new regression), uplink-MTU, and LLDP mountpoint
  workflows passed. The finished tmux session was inspected and removed; its
  durable log remains at
  `/home/awrenn/.local/state/codex-tmux/vmctl1-owner-regressions.log`.

MTU owner boundary confirmed from pinned NICo source
`cefabca687c50384d52161eea744349b947fb7ba`:

- `crates/dpf/src/sdk.rs` generates interface service-chain switches with
  `service_mtu: None`. The current configuration path supplies no per-uplink MTU
  to this renderer. DPF's default remains 1500; the existing example helper
  configures 9000 only after creation and leaves tenant chains unchanged.
- `crates/api-core/src/setup.rs::initialize_dpf_sdk` calls
  `create_initialization_objects` at API startup.
  `crates/dpf/src/repository/kube.rs` applies the DPUDeployment with forced
  server-side ownership under `carbide-dpf-sdk`. A one-shot example patch is
  therefore not a durable owner input. No supported skip-only-initialization
  setting was found in this pinned path; disabling DPF entirely is not a fix.
- Proposed decision requiring explicit authorization: expose and render a
  supported per-uplink service-chain MTU in NICo, preserving current defaults
  and tenant-chain settings, with regression coverage. No NICo source has been
  modified for this proposal. Do not substitute a reconciliation-fighting
  controller, disable NICo/Argo, or change every service chain's default MTU.

Execution boundary and remaining acceptance:

- Read-only Spark checks found the matching installed client/daemon, all 14 lab
  VMs running, and the E2E driver lock free. No new E2E, image build, deployment
  mutation, VM restart, or disk replacement was performed in this continuation.
  Preserve the working retained lab and verify drivers again before a new run.
- Rebuilds remain explicit Docker-style parent-before-child operations through
  `vm image build --no-cache`; changing a child does not rebuild a parent. No
  builder/cache/core workaround has been introduced. The parent rebuild list
  and clean-image/reboot/third-host isolation gates above remain outstanding.
- The current message does not authorize Git operations. The Scout/NICo image
  builders initialize temporary repositories, add origins, fetch the pinned
  source, check out detached revisions, and initialize pinned submodules;
  native NVUE also uses its own configuration Git repository during apply.
  These workflows have not been invoked. Obtain fresh, operation-specific
  authorization before invoking them; prior session-wide authorization does
  not override the current AGENTS.md rule. No workspace Git, commits, pushes,
  or hardware-gated secret access occurred in this continuation.

### Approved modeled-uplink MTU headroom — September 10, 2026

The user declined the proposed NICo core MTU change and explicitly accepted
the shim setting MTU to requested + 50. This supersedes the core-change proposal
above; no NICo source patch is planned or authorized for this issue. Treat the
50 bytes as an approved accommodation for this lab's IPv4 VXLAN path, not a
verified assertion about physical BlueField MTU accounting or arbitrary tunnels.

Implemented locally:

- `src/ovs-cni` adds 50 only for an existing modeled SF requested as dpdk on
  `p0_if`/`p1_if`. The existing bind-mounted auxiliary-bus/SF/veth identity checks
  still gate adaptation. Real devices, host-facing PF/VF chains, and tenant
  interfaces retain their MTU. The unchanged upstream CNI performs attachment
  and sets the modeled endpoint/representor MTU; no new forwarding agent exists.
- Preserve the pinned handler's effective-MTU selection: a valid args.cni.mtu
  overrides the NAD MTU. Thus NAD 9000 plus DPF argument 1500 becomes argument
  1550, not 9050. Ignored zero/out-of-range arguments remain ignored, unknown
  fields retain full precision, and malformed input remains an upstream error.
  ADD/CHECK share the translation. Repeated original requests or an already
  translated request do not accumulate headroom. Unspecified MTUs are not
  invented; DEL is not blocked by headroom validation. Requests above 9165 fail
  before allocation, keeping the adjusted value below the pinned argument limit
  of 9216 and preventing arithmetic overflow.
- Removed the automatic `configure-hbn-uplink-mtu.sh` invocation from
  `provision-dpf.sh`. The old helper/filter remain explicitly documented legacy
  diagnostics, not the default configuration path. NICo/DPF service-chain
  generation and reconciliation are unchanged.
- Added Go regressions for both uplinks, precedence, bounds, pass-through,
  idempotence, delegation, and original linked-handler arguments. The new MTU
  test failed against the original translation before the implementation; the
  workflow guard also failed while provisioning still called the old helper.
  Both now pass.
- Extended only the disposable CNI fixture with two uplink attachment cycles:
  NAD 9000 plus DPF request 1500 must yield actual MTU 1550 on both SF ends and
  OVS mtu_request, pass native CHECK, and carry bidirectional 1550-byte IPv4 DF
  packets. The retained-SF fixture path does not run the extra MTU slice. Shell
  syntax checks passed; these new kernel/OVS assertions have NOT run on Spark.

Validation and artifacts:

- `vmctl1-cni-headroom` exited 0: default CNI race tests, all example Go tests,
  uplink-MTU workflow, DPF lifecycle/native-HBN workflows, source-linked race
  tests, and the linked ARM64 build passed. Finished tmux session inspected and
  cleaned; log remains at
  `/home/awrenn/.local/state/codex-tmux/vmctl1-cni-headroom.log`.
- Build outputs: `/tmp/vmctl1-cni-headroom.droTbWHM`. Linked `ovs` SHA-256:
  `af66c7a64033b5d33d28649d59e47f25c834c4d1d652af46ac6cbf73697fa576`.
  Used the exact shipped source archive with SHA-256
  `eaa6af2f4c69ca09a27561252ddc55c5f0c3d42d18002967e22f76ae94f42097`;
  all archived Go sources were checksum-verified unchanged before/after build.
  No Git operations, source fetches through Git, or core edits occurred.

Next live gate, NOT completed: package/deploy the new CNI container image, then
test with native uplink serviceMTU 1500 so the retained 9000-byte override cannot
mask this fix. Confirm actual 1550-byte representors and repeat bidirectional
tenant HTTP/full-size DF ping after pod replacement. This particular fast loop
needs only a rebuilt CNI container image, not a new DPU OS or NICo parent. Earlier
unrelated parent-image rebuilds remain necessary before a full clean E2E and
must still be explicit Docker-style parent-before-child builds.

Spark was not accessed or mutated in this implementation turn. Its earlier
two-host success remains evidence for the 9000-byte configuration, not this new
shim. No new VM, live deployment rollout, native NVUE apply/Git activity, image
publication, or E2E driver was started. Preserve the retained 14-VM lab; obtain
any required fresh Git authorization before a live workflow that invokes Git.

### Clean owner journey first — September 10, 2026

The user now requests the clean build/flow BEFORE the proposed retained-cluster
CNI rollout. Do not first mutate the working lab to validate +50. The next
acceptance run starts with a fresh control plane and empty host/DPU target disks,
then uses ordinary Expected Machine enrollment, DPF installation, native HBN,
NICo host boot selection/installation, and tenant allocation. Do not carry the
retained 9000-byte service-chain override or manual live repairs into this run.

Build policy remains Docker semantics: manually force-rebuild each changed
parent with an explicit `vm image build --no-cache` shell command before its
descendants. Reuse unchanged base images. No core/builder/cache fixes. The new
CNI container, BMC parent, DPU OS, and control-plane layer containing embedded
host/DPU installers must include their current example inputs; audit the exact
parent/input graph before executing. No source patch to NICo for MTU.

Preflight: Spark's installed client and actual daemon process 3552068 matched
SHA-256 8134a20119c0988c2cfd0baeea453c1e48dfe2f7dfab326ce90c753779ef37ec.
All 14 retained lab VMs are running, the prior DPF E2E lock is free, and no
matching run/prepare/enroll/provision/tenant driver was found. Seven other
NICo-named remote tmux panes are already dead (mixed exit 0/1); they were not
started, killed, or cleaned by this continuation. Spark has about 2.2 TiB free.
Recheck drivers immediately before launching the single supervised clean run.

Pending explicit authorization; NONE of these operations has run:

1. Replace only Spark's `nico-local-dpf` stack, including its 14 VMs, writable
   runtime disks, and any stack-owned persistent volumes, using
   `vm stack down --force --remove-orphans --volumes nico-local-dpf` after final
   target/ownership verification. This discards the retained deployment;
   current guest state is not recoverable without a separate export. Preserve
   the source, durable logs, and image artifacts. Build new artifacts before
   teardown where resource capacity permits. Do not destroy unrelated stacks.
2. Build-internal Git in temporary NICo source directories and image-builder
   `/opt/nico`: `init`, `remote add origin`, shallow `fetch --no-tags`,
   `rev-parse`, detached `checkout`, `submodule update --init --recursive
   --depth 1`, and build-version reads `describe`/`diff`. Origin is
   `https://github.com/NVIDIA/infra-controller.git`, pinned detached revision
   `cefabca687c50384d52161eea744349b947fb7ba`, not a moving branch. Submodule
   download/checkout scope is the pinned mkosi/iPXE revisions from
   `https://github.com/systemd/mkosi.git` and `https://github.com/ipxe/ipxe.git`.
3. Cargo's local Git initialization/fetch/detached checkouts for locked build
   dependencies (cache directories only): NVIDIA/libredfish v0.47.1 at
   `6cff6843cd09dfee5b066ea6f16c2b9c69ca5953`, dsx-ai-factory/nv-rms-client
   v0.10.1 at `4bbd502d3d9822fb1dcb8d205b7edaecabb497a6`, and kube-rs/kopium
   at `f2e69f0cbae446123ce11ac3a192d9940a56d434`. Remote impact of build/source
   Git operations is download/read only; no pushes or remote branch/tag edits.
4. Native NVUE's configuration-store Git inside HBN containers on the three
   fresh lab DPUs, `/var/lib/nvue/config`: initialization, add, native unsigned
   revision commits, log, native revision branch/checkout operations, and forced
   revision/apply tags. This requires an explicit exception to commit signing
   only for NVUE's internal store; no workspace Git or signing-key access.

The current clean-flow request does not itself authorize those Git operations.
No builds, image publication, teardown, native NVUE activation, or E2E have
started in this continuation. New authority is required before proceeding.
Once authorized, supervise one durable-log driver; pause for evidence on a
failure instead of launching a competing run or silently destroying that run.
Acceptance must include actual 1550-byte modeled uplink representors under
native 1500-byte service chains, bidirectional tenant HTTP/full-size DF ping,
and clear separation of clean-flow success from later reboot/isolation gates.

### Clean-build execution checkpoint — September 10, 2026

The user's reply, "Git commands are authorized", authorizes the enumerated
build-internal/source-dependency and native NVUE operations above, including
the native configuration-store exception. It does not authorize workspace Git,
pushes, signing-key access, or the separately requested retained-stack deletion.
The retained 14-VM deployment has NOT been stopped, replaced, or re-enrolled.

Fresh Spark staging is `/home/devtech1/nico/clean-dpf.RqNnlmN0`, with source in
`repo/`, newly built example programs in `inputs/`, and the new CNI in `cni/`.
The local scratch counterpart is `/tmp/vmctl1-clean-build.i2juKsZn`.
Do not overwrite the earlier retained input directory
`/home/devtech1/nico/vmctl1-real-dpf.moqZzfry`.

Errors found and addressed in this build pass:

- The first staging copy accidentally included the checkout-local `.vm.cfg`,
  whose state-dir points to `/home/awrenn/.config/vm`. The first driver failed
  at `vm image ls`, before any image build, trying to use that path on Spark.
  Removed only that newly copied remote config; the original local file is
  untouched. Exclude `.vm.cfg` as well as `.git` and local outputs from every
  subsequent source sync. This was a staging error, not a builder/cache bug.
  The failed driver was confirmed stopped and its build lock free before the
  replacement driver started. Its durable log is retained.
- The BMC mock build consumes four separate authorized feature patches, but
  `library/nico/lab` staged and installed only three. Added the existing
  `once-libvirt-boot-override.patch` to the lab image file provisioners and
  install steps. No BMC feature patch was altered or combined and no new core
  source patch was introduced. The new explicit workflow
  `tests/bmc-patch-staging/test.sh` verifies all four inputs reach the builder
  byte-identically. It failed against the missing input and passes with the
  packaging fix. During test development its shell parser needed correction
  for the last `; do` list item and for repeated HCL closing braces; these were
  test-harness issues, not additional runtime failures. It is now included in
  the DPF lifecycle workflow and passed locally and on Spark.
- A read-only follow-up used a non-login SSH shell without Spark's installed
  `vm` PATH and returned `vm: command not found`. Repeated it with the matching
  installed client's directory explicitly on PATH. No VM action occurred in
  the failed check; never substitute a checkout-built client.

Completed build/artifact checks:

- Rebuilt all 19 example Go programs for ARM64. All example Go tests,
  native-HBN, and uplink-MTU workflows passed on Spark. Reused only the
  unchanged, previously validated pinned NICo Scout binary, verifying SHA-256
  `73fa041dd59f644ec132db0fcbddc6dd697432d477fd6cc462677de81882790f`.
- Packaged the new linked CNI as
  `localhost/nico-local-ovs-cni:af66c7a64033b5d3`, image configuration digest
  `sha256:240dc0280229a1a633ceda634ea5306bfa0dec42bb394814c8e43f9b20adc0b3`.
  The linked binary and unchanged upstream marker/mirrors/source/version were
  verified. This image has NOT been published to the retained cluster.
- Explicit `vm image build --no-cache` rebuilt the BMC parent BEFORE its child:
  `library/bmc-arm64:latest` = `57152873e4f7`,
  `nico-local-dpf/bmc` = `097d7282f2ba`.
- Explicitly rebuilt `nico-local-dpf/dpu-os` = `f8048fd64739` and
  `nico-local-dpf/host-os` = `4c70fd5dc01e` from unchanged cached bases.
  Normal cache-resolving commands retained the blank DPU/host seed hashes
  `beb614bb5c98`/`8f44af8b876b`; the fabric child produced `82ba519fcdba`.
  The unchanged library ToR parent was reused. Do not describe the fabric
  child as a cache hit: the recorded image list shows a new version.
- Both flattened OS archives and all input binaries passed an independent
  `sha256sum -c` check after the build. Full hashes and image inventory are in
  `os-archives.sha256`, `example-inputs.sha256`, and
  `images-after-small-layers.txt` under the new Spark staging directory.
- Supervised driver `vmctl1-clean-small-layers-2` reached its final PASS marker
  and produced every expected artifact. Its pane is dead and both build/E2E
  locks are free. Spark's tmux did not expose a numeric pane exit status, so
  do not claim an observed exit code 0; completion was checked against the
  strict script's final marker, manifest checks, and image inventory. Its log
  remains at `/home/devtech1/.local/state/codex-tmux/vmctl1-clean-small-layers-2.log`.
- Local `vmctl1-clean-bmc-staging-regression` exited 0 with the full DPF
  lifecycle workflow, including the new BMC packaging regression. Its log is
  `/home/awrenn/.local/state/codex-tmux/vmctl1-clean-bmc-staging-regression.log`.

Remaining boundary:

- Installed client/daemon checksum still matches the preflight above; all
  14 lab VMs remain running. The unrelated `dante-dpf-build-1260-ubuntu` VM is
  also running and must not be touched. No example E2E driver was started.
- Spark has approximately 16 GiB available while the remaining ARM NICo image
  and DPF builders each require 24576 MiB. Do not overcommit these builds or
  stop the unrelated VM. Obtain the outstanding retained-stack teardown
  authorization before freeing its resources and starting the large layers.
- Explicitly rebuild the current NICo images parent (including the rebuilt
  example flint input), then its DPF parent, then the lab control-plane child
  with both new OS archives and the four-patch packaging fix. A child build
  does not rebuild its parent. No builder/cache/core workaround is permitted.
- Then perform one supervised clean owner journey and the requested network
  acceptance. The +50 shim has still NOT passed a live kernel/OVS or tenant
  traffic test; the older two-host result used the retained 9000-byte override
  and is not evidence for this new clean flow.

### Retained tenant SSH gate — September 10, 2026

The user requested testing SSH between existing instances and a local NICo UI
forward BEFORE any teardown. Preserve all 14 retained VMs; no clean-flow build,
stack replacement, network configuration change, or Git operation was performed
for this gate.

- UI: local tmux session `vmctl1-nico-ui-forward` runs an SSH forward through
  Spark, bound only to `127.0.0.1:18443`, forwarding Spark's existing publication
  on the same port. `https://127.0.0.1:18443/admin/` returns NICo's Basic login
  challenge. The user requested and received the generated lab UI credential;
  do not persist that password here. Leave this user-requested tunnel running.
  Local log: `~/.local/state/codex-tmux/vmctl1-nico-ui-forward.log`.
- The authenticated test used the existing port-22 SSH servers on tenant
  `10.123.0.1`/`10.123.0.3`, binding the source tenant address explicitly.
  Routes used `enp0s4` through the corresponding /31 DPU gateway, not the admin
  network. Temporary per-host Ed25519 keys were source-restricted in the peer's
  existing authorized_keys; peer host keys were obtained via the management
  channel and strictly checked. No sshd configuration change or restart.
- `vmctl1-tenant-ssh-pair` exited 255 on host 1 -> host 2: SSH timed out before
  authentication completed. The error path stopped before its reverse login
  attempt. Cleanup removed both temporary keys and restored both original
  authorized_keys files, verified by their before/after SHA-256 checks.
- A separate read-only diagnostic tested BOTH directions. TCP connection and
  SSH banners succeed, but each stalls after `expecting SSH2_MSG_KEX_ECDH_REPLY`.
  Both SYN/SYN-ACK advertise MSS 8960. The 1568-byte TCP payload at sequence
  43:1611 is repeatedly retransmitted without acknowledgment; a later 1232-byte
  payload is selectively acknowledged past that missing segment. This is
  evidence of size-dependent packet loss, not an authentication rejection.
- Both hosts' actual `enp0s4` MTUs are 9000. Their
  `/run/systemd/netif/leases/3` records contain `MTU=9000`, and their generated
  networkd configuration has `UseMTU=true`. The larger value comes from DHCP,
  not a local manual MTU change in this test. Pinned NICo source
  `crates/api-core/src/network_segment/allocate.rs` sets generated FNN tenant
  linknet MTU to 9000. This is the likely upstream owner path; its persisted
  live network-segment records have not yet been inspected in this gate.
- Fresh 1500-byte IPv4 DF pings still pass 2/2 with zero loss in BOTH directions,
  as do small pings. Earlier tiny HTTP and fixed-1500-byte ping success did NOT
  establish that the advertised 9000-byte tenant MTU works or that ordinary
  SSH/bulk TCP works. Do not describe networking as fully passing.
- Diagnostic driver `vmctl1-tenant-ssh-diagnose` reached its final DONE marker;
  both SSH handshake attempts were explicitly timed out at 12 seconds. Its
  tmux pane did not expose a numeric exit status. All captures were bounded and
  finished, both finished test sessions were cleaned, the E2E lock is free,
  and all 14 retained VMs remain running. Only the requested UI tunnel remains.
  Remote logs are under `/home/devtech1/.local/state/codex-tmux/` with those
  session names. Scripts and copied logs are local in
  `/tmp/vmctl1-ssh-pair.yfQ5wGkP`; no private keys were copied there.

New acceptance blocker: reconcile NICo's DHCP-advertised tenant MTU with the
actual modeled datapath before claiming SSH/networking success or tearing down
the evidence. The +50 uplink accommodation does not by itself settle the
separate 9000-byte tenant versus smaller host-facing path mismatch. Do not
silently change SSH algorithms, clamp TCP MSS, disable DHCP MTU handling, or
patch core code to hide this. Investigate the supported owner configuration
and agree the correction before applying it, then repeat authenticated SSH in
both directions and add a multi-packet/bulk TCP acceptance gate.

### Controlled 1500-versus-1550 boundary comparison — September 10, 2026

The user authorized proceeding and specifically requested capturing the
1500/1550 difference. Conducted a reversible experiment on the retained two-host
deployment, not a permanent tenant override or a new clean E2E run. No Git,
NICo/DPF core patch, NVUE apply, Argo pause, CNI rollout, service-chain mutation,
VM restart, or teardown was performed. The requested UI tunnel remains running.

Control variables and ownership:

- Both tenant interfaces `enp0s4` originally had MTU 9000 from DHCP. Temporarily
  set the kernel interfaces to 1500 without changing DHCP or networkd files.
  Each traffic check asserted that they remained 1500 throughout the probe.
- Native HBN `p0_if`/`p1_if` endpoints stayed at 9216. This is their native
  post-startup setting; do not require a steady-state endpoint of 1550 merely
  because the new CNI initially creates both SF ends at 1550. The limiting
  modeled OVS-side representor is the boundary tested here.
- DPU 1 uplinks map to `pf0sf16`/`pf0sf39` (ifindices 43/89); DPU 2 maps to
  `pf0sf43`/`pf0sf46` (97/103). Resolved them through HBN's live peer indices,
  verified veth identity and OVS `system` type, and snapshotted matching kernel
  MTU/OVS mtu_request of 9000 before mutation. Both peers on both DPUs were
  set to 1500 for case A, then 1550 for case B. No other port was changed.
  Checked original HBN pod UIDs and unchanged native endpoint MTUs.
- Both directions used the actual tenant /31 gateway path and port-22 SSH
  servers. Temporary source-restricted keys, strict peer-host-key checking,
  and explicit source address binding matched the previous SSH gate. An 8 MiB
  zero stream was offered to remote sha256sum; no tenant payload files created.

Observed results, BOTH directions:

| Tenant MTU | Modeled uplink peers | Small DF ping | 1500-byte DF ping | Authenticated SSH | 8 MiB SSH transfer |
|---|---|---|---|---|---|
| 1500 | 1500 | 2/2 replies | 0/2 replies | timeout (255) | not run |
| 1500 | 1550 | 2/2 replies | 2/2 replies | user vm; tenant source/destination verified | timed out at 15 seconds (124) |

The corrected 1550 run verified these SSH connections explicitly:
`10.123.0.1:41563 -> 10.123.0.3:22` and
`10.123.0.3:45091 -> 10.123.0.1:22`. This is real authenticated SSH success
under the temporary 1500/1550 configuration, not merely an open port.

Capture accounting:

- Both cases show inner IP length 1500 and outer UDP/IPv4 length 1550, VNI
  62065, VTEPs 10.120.0.243/10.120.0.242. The difference is exactly 50:
  outer IPv4 20 + UDP 8 + VXLAN 8 + inner Ethernet 14. The capture's `length
  1570` is the 1550-byte IP packet plus the 20-byte Linux cooked-capture header,
  not an additional 20 bytes of VXLAN overhead or the physical Ethernet size.
- At 1500 peers, HBN captures showed outer-1550 packets leaving (11 on DPU 1,
  10 on DPU 2) but zero outer-1550 incoming packets on either DPU.
- At 1550 peers, corresponding counts were DPU 1 outgoing 47/incoming 4,
  DPU 2 outgoing 4/incoming 46. These are bounded capture samples, not packet
  loss ratios: capture start/end differ and the 200-packet limit is reached.
- Bulk traces show acknowledgment progress alongside sequence gaps/SACKs and
  retransmission. The 15-second timeout does not establish a root cause or
  prove all data stopped moving. Do not claim checksum/offload failure, normal
  performance, or bulk-transfer success without a longer instrumented test.

Harness error and regression:

- First driver `vmctl1-mtu-compare` correctly measured the 1500 failure and
  1550 full-size ping success. Successful SSH then consumed the enclosing
  `bash -s` script's stdin, so the remaining SSH-result/bulk assertions were
  never executed. Its nominal status 0 is NOT an SSH/bulk pass for case B.
- Fixed the control SSH invocation with `ssh -n` (not the bulk SSH invocation,
  which intentionally consumes its data pipe), and added required result-row
  and outcome assertions so missing checks cannot produce a passing driver.
- `test-ssh-stdin.sh` executes the actual extracted SSH command against an
  stdin-draining fixture. Removing `-n` reproduces the missing follow-up check;
  the fixed command passes. Verified locally and on Spark. No permanent
  repository test source was modified for this temporary harness repair.
- Confirmed the first driver stopped, restored all original MTUs/key files,
  released the E2E lock, and cleaned its finished tmux session before starting
  the corrected 1550-only driver. That driver reported status 1 because both
  bulk checks timed out; it restored originals and its finished session was
  also inspected/cleaned. Spark tmux exposed no numeric pane status; use the
  explicit driver results and restoration checks, not an invented exit code.

Artifacts:

- First remote stage: `/home/devtech1/nico/mtu-compare.ANhXmLlj`;
  log `/home/devtech1/.local/state/codex-tmux/vmctl1-mtu-compare.log`.
- Corrected 1550 stage: `/home/devtech1/nico/mtu-compare.Eye2tyBQ`;
  log `/home/devtech1/.local/state/codex-tmux/vmctl1-mtu-confirm-1550.log`.
- Each stage contains per-DPU `capture-hbn-N.mtu-M.log`, per-host traffic logs,
  and baseline/after link, pod and OVS JSON. Local copies and harness/regression:
  `/tmp/vmctl1-mtu-compare.jKKKqZpL/{first-run,confirm-1550}`. No private SSH keys
  left their guest or remain after cleanup; both original authorized_keys file
  hashes were restored after each driver.
- Corrected the example README's false statement that tenant hosts remain at
  1500. It now separates the conditional 1500/1550 budget from live DHCP 9000
  and records this limited A/B result and the unfinished bulk gate.

Remaining: the 50-byte difference is now measured, but the permanent DHCP
9000 versus modeled host-facing 1500 mismatch is NOT fixed. The pinned
NetworkSegment API has create/show/delete/attach-VPC operations and no MTU
update operation; generated FNN linknets hardcode MTU 9000. Do not patch its
database, change allocation semantics, or introduce a core source patch without
the corresponding design decision/authorization. Restoring the original tenant
MTUs means ordinary retained-lab SSH remains subject to that original mismatch.
The newly packaged +50 CNI has still not been deployed in a clean owner flow.

### Bulk SSH ingress fix — September 10, 2026

The user's "lets finish" continuation retained the existing lab and tested the
remaining bulk-transfer failure. No Git operation, NICo/DPF core change, NVUE
apply, Argo pause, pod replacement, OVS restart, or VM restart was performed.

Controlled experiment and result:

- Read-only checks found GRO enabled on both modeled DPU `host0` ports. OVS
  used the `netdev` datapath with hardware offload disabled and no userspace
  TSO enablement. Previous bulk captures showed TCP sequence gaps followed by
  successful individual retransmissions, suggesting receive coalescing before
  userspace OVS. The hypothesis was tested, not treated as an established cause
  solely from those captures.
- After confirming the previous driver had stopped and both locks were free,
  `vmctl1-bulk-gro` repeated the corrected 1550-only harness. Both tenants were
  temporarily 1500, all four modeled uplink peers 1550, and native HBN's
  endpoints remained unchanged at 9216. The only new networking variable was
  `ethtool -K host0 gro off` on DPU 1 and DPU 2. The 8 MiB payload, 15-second
  deadline, SSH algorithms, authentication, and tenant path were unchanged.
- BOTH directions passed small and full-1500-byte DF pings (2/2 each), real
  authenticated SSH as `vm`, and the complete 8 MiB zero-stream transfer with
  SHA-256 `2daeb1f36095b44b318410b3f4e8b5d989dcc7bb023d1426c492dab0a3053e74`.
  Connections were `10.123.0.1:55591 -> 10.123.0.3:22` and
  `10.123.0.3:34237 -> 10.123.0.1:22`. Both result rows report
  `small_ping=0 full_ping=0 ssh=0 bulk=0`; the preceding GRO-on run timed out
  both bulk transfers at the same 15-second limit.
- The driver explicitly reported status 0 after waiting for its bounded
  captures, restoring GRO on, restoring all original tenant/uplink MTUs to
  9000, deleting its exact temporary keys, and verifying both original
  authorized_keys hashes. The dead tmux pane again exposed no numeric status;
  the explicit driver report and restoration checks are the evidence. Its
  finished session was cleaned before installing the validated fix.

Source, tests, and retained deployment:

- `examples/nico-local-dpf/src/host-link/main.go` now disables GRO only on
  modeled `host0`, before attaching it to OVS. Failure returns a classified,
  cause-preserving diagnostic and prevents OVS setup/readiness. It does not
  change tenant offloads, tenant DHCP/MTU, native HBN, routing, SF ownership,
  OVS TSO settings, or any core component. `ethtool` was already in the DPU
  image package list; no new dependency or service was added.
- The regression tests were added first and failed against the old code:
  the ordered command test found the missing ingress operation, and the
  offload-failure test observed erroneous success. Both pass with the fix.
  Tests also assert the exact diagnostic text, error classification, wrapped
  cause, absence of OVS changes/readiness on failure, and the original
  transparent-link command sequence after successful offload setup.
- Local supervised job `vmctl1-host-link-regression` exited 0: all example Go
  packages, the host-link race test, and the explicit host-link-owner shell
  workflow passed. Built ARM64 with VCS stamping disabled; no Git was used.
  Executable SHA-256:
  `ac41fd7527beaa384da12e71058b3d3f582c232c95d6a724e96066ed3b37b9ed`.
- Supervised `vmctl1-host-link-gro-install` verified and installed that binary
  at `/usr/local/libexec/nico-local-host-link` on both retained DPUs, then
  applied and verified the single live GRO-off operation. The existing
  host-link services remained active; their full OVS setup was NOT rerun.
  The binary is installed for subsequent starts, but boot-time execution of
  the rebuilt image is still untested. DPU 3 was not modified.
- Original executables are retained in DPU 1's
  `/tmp/nico-host-link-gro.JgY8eZ0c/nico-local-host-link.before` and DPU 2's
  `/tmp/nico-host-link-gro.OLKlMxL1/nico-local-host-link.before`, alongside
  original offload snapshots. These are per-guest recovery artifacts, not
  additional services. Installation reached its final PASS marker.
- README records the validated offload accommodation and distinguishes the
  conditional 1500/1550 success from the unresolved clean-flow acceptance.

Artifacts and remaining boundary:

- Spark experiment stage: `/home/devtech1/nico/mtu-compare.PN1BMdqk`.
  Logs: `/home/devtech1/.local/state/codex-tmux/vmctl1-bulk-gro.log` and
  `/home/devtech1/.local/state/codex-tmux/vmctl1-host-link-gro-install.log`.
  Local scripts, captures/results, copied logs, and ARM64 binary:
  `/tmp/vmctl1-bulk-gro.SdMWBvn9`. Local regression log:
  `/home/awrenn/.local/state/codex-tmux/vmctl1-host-link-regression.log`.
- Live GRO is now off, but original DHCP-derived tenant MTUs and retained
  uplink-peer overrides remain 9000. Do NOT claim that ordinary retained-lab
  SSH is permanently fixed: the host-facing path still limits packets to 1500.
  The successful traffic run temporarily matched tenant MTU to that path.
- Pinned NICo's `crates/api-core/src/network_segment/allocate.rs` hardcodes
  generated FNN segment MTU 9000. Its NetworkSegment API has no MTU update
  operation, and no supported generated-FNN-MTU configuration was found in
  the pinned site configuration. A permanent 1500-byte owner configuration
  needs a separately authorized core change/design decision; do not patch
  database records, suppress DHCP MTU, or change allocation semantics to hide
  this. Alternatively, a fully 9000/9050 modeled path would require an agreed
  change to the existing 1500-byte service-chain model, not just this GRO fix.
- The earlier `f8048fd64739` DPU OS and its flattened archive predate this
  host-link change. Explicitly rebuild the DPU OS layer and republish its new
  archive before building the final control-plane child. Treat images like
  Docker: rebuilding a child does NOT rebuild a changed parent. No builder
  or core cache workaround is authorized. The clean CNI rollout and complete
  clean owner journey remain unperformed; do not report the example finished.

### Active MTU update and configuration commit plan — September 10, 2026

SUPERSEDED / REJECTED: do not execute the four planned changes in this
historical section. The prior statement that the user's "Yes" authorized a
NICo core change was incorrect. The user explicitly required "No core patches"
and "we must fix this with config or shim". No proposed core configuration,
migration, or source patch below was implemented. The subsequent proposal to
ignore tenant DHCP MTU and pin the tenant OS at 1500 was also rejected and was
not implemented. Preserve the measured live-test results below as history,
not as the desired deployment policy. The current accepted direction is the
9000-byte tenant / at least 9050-byte modeled uplink experiment recorded after
this section; NICo, DHCP MTU, and tenant OS policy remain unchanged.

The immediate live update uses the previously validated tenant 1500 / modeled
uplink 1550 / DPU host0 GRO-off configuration on nodes 1 and 2. It is NOT a
deployment of a new NICo API binary or a permanent DHCP fix. No tenant DHCP
handling is disabled and no network-segment database record is hand-edited.
Until the owner configuration below is implemented, a DHCP renewal can restore
9000, and a recreated DPF attachment can lose the manually applied uplink MTU.
Do not add a periodic MTU-enforcement script to conceal that remaining work.

#### Planned change 1: NICo-owned FNN MTU configuration

Proposed NICo site TOML, inside the existing `[fnn]` table:

```toml
[fnn]
tenant_mtu = 1500
use_vpc_vrf_loopback = true
```

- Add `tenant_mtu` to NICo's typed `FnnConfig`; omitting it retains today's
  9000-byte default for existing sites. This is NICo site TOML, NOT a new vm
  stack YAML field. Validate the value using the network MTU rules, including
  the IPv6 minimum when allocating an IPv6/dual-stack linknet. The current
  network-definition bounds are 576–9000; do not silently clamp invalid input.
- Thread the configured value through generated FNN allocation into
  `NewNetworkSegment.mtu`, replacing the unconditional 9000 in
  `crates/api-core/src/network_segment/allocate.rs`. Preserve allocation,
  addressing, /31 peers, gateway ownership, VNI, and routing behavior.
- Keep MTU authoritative in the stored network-segment configuration.
  `ethernet_virtualization.rs` currently emits `FlatInterfaceConfig.mtu` from
  `segment.config.mtu`; DHCP consumers also use the segment MTU. Verify these
  normal paths agree. Do not make DHCP and the NICo resource API report
  different effective values with a response-only override.
- Scope the default to automatically generated FNN tenant segments. Leave
  admin, BMC, explicit L2 segments, and unrelated tenants' explicit settings
  unchanged. Add regression tests for omitted default, 1500 opt-in, rejected
  invalid values, IPv4/IPv6/dual-stack allocation, and unchanged unrelated
  segment kinds. The new allocation test must fail against unmodified core.
- Keep this as one distinct upstream feature change. Prefer consuming a
  pinned NICo revision containing it; any interim carried patch must remain
  separately named and limited to this authorization, never folded into BMC
  patches or other example adaptations. The feature is planned, not written
  or built in the current vmctl checkout.

#### Planned change 2: migration of the retained FNN segments

- A new allocation default does not change existing segment records. Add an
  explicit, core-owned migration/update operation for the retained generated
  FNN segments; do not use ad-hoc SQL or delete/recreate tenant instances.
- Resolve exact IDs through the owning instance/VPC relationships, display a
  dry run of expected-old MTU 9000 -> desired MTU 1500, and capture rollback
  data. Update only that explicit set transactionally, checking old values
  and ownership so concurrent changes cause a conflict rather than overwrite.
  The operation must be idempotent, preserve addresses/VNIs/assignments, and
  refuse admin or unrelated segments. Add corresponding regression tests.
- Trigger the normal affected DPU configuration-version change/reconciliation
  and DHCP cache invalidation. Inspect the resulting DPU DHCP service data,
  renew tenant leases through the normal client, and verify DHCP option 26,
  the lease file, and kernel MTU all say 1500. Do not call a kernel-only change
  or a stale lease a completed migration.
- This migration is only for an existing lab. Fresh deployments must require
  neither a migration step nor manual `ip link`/OVS commands.

#### Planned change 3: example configuration and hardware adapters

- After the new NICo binary is available, update the DPF site-values generator
  in `library/nico/control-plane/prepare-core-values.py` to emit the TOML above
  for this example. The existing generic `NICO_NETWORK_MTU=1500` does not set
  generated FNN segment MTU; do not claim it already supplies this policy.
- Generate the same value at image construction and normal launch-time
  topology rendering. Keep static policy in the image build; retain only the
  existing IP/certificate/time-dependent launch work. Keep the default for
  other example variants unchanged unless explicitly selected.
- NICo's current `FnnConfig` rejects unknown fields. Do NOT add `tenant_mtu`
  to the running ConfigMap or an old image before upgrading its API binary.
  Add generator tests for DPF output, other variants' compatibility, and
  identical build/launch policy. Do not invent an unsupported Helm value.
- Include the already implemented Go `host-link` GRO-off change and the
  linked OVS CNI's requested-MTU-plus-50 change in the example artifacts.
  Select the packaged CNI through `DPFOperatorConfig.spec.ovsCNI.cni.image`.
  Keep PF/VF tenant requests at 1500, model only uplinks at 1550, and retain
  native HBN/DPF ownership. Native HBN may set its in-pod uplinks to 9216;
  the modeled OVS-side peer is the limiting 1550 boundary.

#### Planned change 4: parent rebuilds and clean acceptance

- Rebuild the changed NICo source/images parent explicitly, then its DPF
  control-plane parent. Rebuild the DPU OS explicitly with the new host-link
  binary; re-export and hash the resulting OS archive before rebuilding the
  final example control-plane child. Publish/select the new CNI artifact.
- Treat images like Docker: use explicit `vm image build --no-cache` for each
  changed parent before its children. A child build does not refresh its
  parent. Unchanged Ubuntu/ToR/BMC/host layers can be reused when their inputs
  are unchanged. No builder or vmctl cache/core change is part of this work.
- Preserve the active stack until a clean-run teardown is separately agreed.
  Check all previous drivers/captures have exited and both locks are free
  before starting any new owner journey. Do not run large image builders
  beyond Spark's available RAM or stop the unrelated Dante builder VM.
- Add a permanent acceptance gate to the example workflow that checks the
  actual DHCP-advertised/accepted tenant MTU, full-sized DF ping in both
  directions, authenticated SSH using source-bound temporary keys and strict
  peer-key checking, and an 8 MiB checksum-verified SSH transfer both ways.
  Keep SSH control commands from consuming the driver stdin (`ssh -n`),
  while bulk SSH intentionally consumes its payload pipe. Missing results
  must fail, not pass; remove only the temporary test keys on all exits.
- Repeat after DHCP renewal and after an ordinary HBN/CNI attachment
  recreation to prove owner reconciliation preserves the settings. Retain
  the third host's isolation and native FRR/BGP route assertions. A clean
  fresh deployment must pass without runtime MTU overrides, MSS clamps,
  alternate SSH algorithms, legacy HBN shims, or database edits.
- Once all checks pass, prepare separately scoped, signed commits for the
  NICo feature/migration, example configuration plus adapters, and acceptance
  coverage. Obtain authorization for the exact Git operations then; neither
  committing nor pushing is implied by this planning request. Builds that
  fetch/check out NICo or its submodules also require current Git authority.

Execution status: configuration/migration changes and the fresh image rollout
above remain planned. No new NICo binary or site setting was deployed this
turn; the requested immediate live adjustment and its verification completed
as follows.

#### Active deployment result

- Confirmed the installed Spark client and daemon still match SHA-256
  `8134a20119c0988c2cfd0baeea453c1e48dfe2f7dfab326ce90c753779ef37ec`,
  previous drivers were stopped, and build/E2E locks were free. Used only the
  installed client; no Git operation or hardware-secret access occurred.
- `vmctl1-active-mtu` snapshotted the same native HBN pods and mapped peers,
  then applied tenant MTU 1500 on hosts 1/2 and kernel/OVS mtu_request 1550 on
  DPU 1 `pf0sf16`/`pf0sf39` and DPU 2 `pf0sf43`/`pf0sf46`. GRO remained off
  on DPU host0. It would restore originals on a failed traffic check; after
  all checks passed it deliberately retained the new network settings.
- Small and 1500-byte DF pings passed 2/2 in BOTH directions. Authenticated
  SSH connections as `vm` were `10.123.0.1:57273 -> 10.123.0.3:22` and
  `10.123.0.3:45025 -> 10.123.0.1:22`. Both 8 MiB zero-stream transfers
  completed within the same 15-second deadline with SHA-256
  `2daeb1f36095b44b318410b3f4e8b5d989dcc7bb023d1426c492dab0a3053e74`.
- Both required result rows report
  `small_ping=0 full_ping=0 ssh=0 bulk=0`. The driver reported status 0 and
  `retained validated networking=true` after removing its temporary keys and
  verifying both original authorized_keys hashes. All bounded captures
  completed. The finished tmux session was inspected and cleaned; both locks
  were independently checked free. Spark's dead pane again had no numeric
  exit code; use the explicit driver report, not an invented tmux exit status.
- Final independent netlink/OVS checks confirmed both host interfaces still
  1500 and all four uplink peers still 1550, with OVS mtu_request 1550 and
  DPU host0 GRO off. The installed host-link executable remains
  `ac41fd7527beaa384da12e71058b3d3f582c232c95d6a724e96066ed3b37b9ed`.
- Both existing lease files still say `MTU=9000`, `T1=1h`, `T2=5d`, and
  `LIFETIME=1w`. T1 is the lease's renewal interval, not a fresh one-hour
  guarantee from this test. No lease renewal was forced. A renewal may
  restore 9000; the current accepted direction is to make the modeled path
  support that advertised value, not change NICo's MTU policy.
- All 14 lab VMs remain running, including the untouched third host/DPU.
  The unrelated `dante-dpf-build-1260-ubuntu` VM was not changed. The user's
  local UI tunnel remains running; `/admin/` still returns its expected HTTP
  401 authentication challenge. No stack teardown or service restart occurred.
- Remote stage: `/home/devtech1/nico/mtu-compare.cA2X1Rqu`; supervised log:
  `/home/devtech1/.local/state/codex-tmux/vmctl1-active-mtu.log`. Local driver,
  stdin regression, copied captures/results, and log:
  `/tmp/vmctl1-active-mtu.1xA1SbEx`. The stdin regression passed locally and
  on Spark before starting the update.

New diagnostic papercut, not an observed forwarding regression:

- Initial post-checks incorrectly treated `cat /sys/class/net/pf0sf*/mtu` as
  authoritative. They returned 9216 and failed the 1550 assertion on both
  DPUs. Follow-up netlink queries and OVS `mtu`/`mtu_request` all returned
  1550 for the SAME ifindices. `findmnt` confirmed those sysfs directories
  are bind-mounted from the shim's tmpfs snapshots.
- `src/mlnx-sf/main.go:prepareRepresentor` copies mutable netdev attributes,
  including MTU, into that modeled directory. These cached values can become
  stale after CNI or a live netlink update. This is NOT evidence that Argo,
  HBN, or OVS reverted the network settings; the actual MTUs remained correct.
- Record a separately tested hardware-shim follow-up: preserve live kernel
  attributes for mutable netdev state, while fabricating only missing hardware
  identity/discovery attributes. Verify relevant CNI/discovery consumers and
  add a regression changing a live interface MTU after shim initialization.
  Do not "fix" the discrepancy with a periodic rewrite or by changing the
  working packet path. That shim change was not made in this turn.

### Accepted jumbo-path experiment and preflight — September 10, 2026

The user approved trying NICo's existing 9000-byte tenant MTU with a modeled
host-facing path that supports 9000 and modeled IPv4 VXLAN uplinks of at least
9050 (N + 50). Do not patch NICo core or change tenant DHCP/OS MTU policy.
The core FNN setting/migration plan above and the proposed tenant DHCP MTU
suppression are REJECTED, not unfinished implementation tasks.

Read-only preflight results:

- Spark's installed client and actual daemon executable still match SHA-256
  `8134a20119c0988c2cfd0baeea453c1e48dfe2f7dfab326ce90c753779ef37ec`.
  All previous test drivers were stopped, both build/E2E locks were free, and
  all 14 example VMs were running. No VM, service, pod, network, lease, or
  deployed file was changed. The unrelated Dante builder was untouched.
- Both tenant `enp0s4` interfaces remain at kernel MTU 1500 from the prior
  experiment, with DHCP lease MTU 9000. Both DPU `host0` interfaces and native
  HBN host-PF representors are actually 1500. Resolve representors by peer
  ifindex from the live HBN namespace, not by assumed SF numbers or mocked
  sysfs MTU. DPU 1 host-PF peer is `pf0sf43` (ifindex 97); DPU 2 is `pf0sf3`
  (ifindex 17).
- DPU 1 uplink peers `pf0sf16`/`pf0sf39` and DPU 2 `pf0sf43`/`pf0sf46` remain
  at actual kernel/OVS MTU 1550. Native HBN's `p0_if`, `p1_if`, `pf0hpf_if`,
  `vxlan48`, and `vlan4024_l3` are all 9216. Physical modeled DPU `p0`/`p1`
  are 9216. Raising only the uplink representors is insufficient.
- The owning control-plane `DPUDeployment/nico-deployment-v2` still has the
  historical uplink serviceMTU 9000 overrides but host-PF/VF serviceMTU 1500.
  The first inspection mistakenly queried DPUDeployment in the DPU cluster;
  it failed cleanly because that resource lives in the management cluster.
  After checking the driver had exited and cleaning its exact tmux session,
  the corrected read-only inspection completed with explicit status 0.
- The vm-managed host-link networks are themselves configured at MTU 1500.
  Read-only namespace inspection confirms bridge AND both TAPs are 1500:
  - host-link-1: namespace anchor PID 971956, bridge `vmb042c48693d19`, TAPs
    `vmtc6f8b5620a45` and `vmt02491fada9bf`;
  - host-link-2: namespace anchor PID 972012, bridge `vmb78cab89fbf4e`, TAPs
    `vmt923b0127a1b2` and `vmt9acdf3b74aa6`.
  These are observations, not stable identifiers for a later mutation;
  re-resolve and validate ownership immediately before any approved change.

The retained jumbo traffic experiment has NOT run. The installed `vm network`
CLI has no in-place MTU update, and stack reconciliation rejects a changed
saved network MTU with a recreation requirement (`internal/stack/service.go`,
`networkChanged`). Per AGENTS.md, stop at that CLI limitation rather than
editing vm state, directly changing managed runtime networking, or tearing
down the retained stack without a new decision. An explicitly authorized
exception for reversible Linux MTU-only changes to these two bridges/four
TAPs would allow the retained-lab experiment without a reboot or core patch;
that exception was subsequently granted by the user's "yes you may". The
execution and successful jumbo results are recorded in the next section.

After resolving that restriction, the experiment must snapshot and restore
all affected boundaries on failure; retain successful settings only after
9000-byte DF pings (8972-byte ICMP payload), authenticated tenant-source-bound
SSH, and checksum-verified 8 MiB transfers pass in BOTH directions. Capture
the 9050-byte outer VXLAN packets; preserve GRO-off on DPU host0, native HBN
routes, DHCP configuration, and both original authorized_keys files. Do not
use tenant MTU suppression, MSS clamping, or smaller test packets to declare
the advertised 9000-byte path working.

Durable work remains pending validation: align the existing example host-link
network MTU values, DPU host-link Go adapter/networkd settings, and the modeled
DPF service attachments through supported config or the hardware shim. The
current CNI's uplink-only requested+50 behavior already handles 9000 -> 9050
but does not raise host-PF attachments. Do not silently claim native DPF
serviceMTU 1500 means a 9000-byte Linux veth; record the chosen adaptation and
cover it with failing-before/passing-after regressions. No core or tenant OS
source was edited. Future image builds must explicitly rebuild changed
parents before children, exactly like Docker; no builder/cache changes.

Evidence is retained in `/home/devtech1/nico/jumbo-mtu.KKglLWZv` on Spark and
`/tmp/vmctl1-jumbo-mtu.VR3mkq0J/observations` locally. The tmux-dispatch skill
supervised `vmctl1-jumbo-inspect` and `vmctl1-jumbo-inspect-2`; both finished
sessions were inspected and cleaned while their durable logs were preserved.
Both locks were checked free afterward. No Git operation or hardware-secret
access occurred.

### Retained 9000/9050 path validated — September 10, 2026

The user's "yes you may" authorized the narrowly requested exception to use
Linux MTU-only operations on the two existing vm-managed host-link bridges
and their four TAPs. This is NOT permission to edit vm state, invoke QEMU or
image builders directly, run Git, patch NICo core, or recreate the retained
lab. No such operation occurred.

`vmctl1-jumbo-test` resolved the current host/DPU attachments through the
matching installed `vm`, verified their generation/namespace identity, and
snapshotted the six bridge/TAP interfaces plus both tenant interfaces and
eight DPU ports (host0, host-PF SF, and two uplink SFs per DPU). The driver
also verified both host0 ports already had GRO off. The original native HBN
pod UIDs and endpoint MTUs were checked; no HBN pod or VM was restarted.

Applied runtime values:

- Both host-link bridges and all four TAPs: 9000.
- Both tenant `enp0s4` and DPU `host0` interfaces: 9000. Tenant lease files
  remain `MTU=9000`; no DHCP suppression, host netplan override, or site-policy
  change was made.
- HBN host-PF representors: DPU 1 `pf0sf43`, DPU 2 `pf0sf3`, both 9000.
- Uplink representors: DPU 1 `pf0sf16`/`pf0sf39`, DPU 2 `pf0sf43`/`pf0sf46`,
  all 9050. Real netlink MTU and OVS mtu/mtu_request were checked, not the
  shim's stale sysfs snapshots. Native HBN endpoints remained at 9216.

Results in BOTH directions (`10.123.0.1` <-> `10.123.0.3`):

- Small and 1500-byte DF pings: 2/2 replies per size/direction.
- 9000-byte DF pings (`ping -M do -s 8972`): 3/3 replies per direction.
- Authenticated SSH as `vm`, using tenant-source-bound connections, strict
  peer host-key checking, and temporary source-restricted keys: passed.
  Connections were `10.123.0.1:49965 -> 10.123.0.3:22` and
  `10.123.0.3:42685 -> 10.123.0.1:22`.
- 8 MiB zero streams over SSH: both completed within the unchanged 15-second
  deadline with SHA-256
  `2daeb1f36095b44b318410b3f4e8b5d989dcc7bb023d1426c492dab0a3053e74`.
- Each required result row reported
  `small_ping=0 full_ping=0 jumbo_ping=0 ssh=0 bulk=0`.
- Both native HBN captures contain unfragmented outer IPv4/VXLAN packets of
  length 9050, carrying inner IP length 9000. The tcpdump `any` capture's
  length 9070 includes its 20-byte cooked-link header; it is not extra tunnel
  overhead. Thus N+50 works for N=9000 on this tested IPv4 path as well as the
  earlier N=1500 comparison.

All bounded captures finished, final MTU/OVS checks and pod identity checks
passed, and the driver reported status 0 with validated networking retained.
It removed its temporary SSH keys and verified both original authorized_keys
hashes. The finished tmux session was inspected and cleaned and both locks
were independently verified free. Its cleanup supports restoring all changed
MTUs on failure; that rollback branch was not needed in this successful run.

Validated host-wire settings were also recorded locally, not left only in the
running lab: all three existing host-link network `mtu` values in `vm.yaml`
are now 9000, `src/host-link` requests 9000 for host0, and the DPU host0
networkd file preserves 9000. These are example configuration/Go shim changes,
not new YAML fields, parser changes, core patches, or tenant OS changes.
The updated Go command regression failed against the old 1500 implementation
and passed after the fix. The new `tests/jumbo-host-link/test.sh` workflow
failed against the old configuration and passed after the fix, also checking
unchanged 9216 uplinks, 1500 management networks, and no DHCP on DPU host0.
Host-link and OVS CNI package tests, the host-link ownership workflow, and the
legacy uplink-helper scoping workflow all passed. Go commands used
`GOFLAGS=-buildvcs=false` to avoid unauthorized Git provenance operations.

This is a RETAINED-LAB pass, not completion of durable/fresh provisioning.
The saved active vm network definitions are still 1500, the deployed
host-link binary/networkd files have not been replaced by these local changes,
and DPF still declares host-PF serviceMTU 1500. Network/service reconciliation,
restarts, or attachment recreation may lose runtime MTUs. The CNI image and
DPF attachment config/shim solution, explicit changed-parent image rebuilds,
and full fresh owner journey remain outstanding. Do not claim the existing
uplink-only CNI translation or these host-wire source changes alone solve
every persistent boundary. Keep image-parent rebuilds manual, like Docker;
do not change core/builder caching or rebuild unchanged parents implicitly.

Driver, snapshots, traffic logs, and captures on Spark:
`/home/devtech1/nico/jumbo-test.0hShreyp`; durable supervised log:
`/home/devtech1/.local/state/codex-tmux/vmctl1-jumbo-test.log`.
Local copies and stdin regression: `/tmp/vmctl1-jumbo-test.abTh844B`.

Independent post-driver checks confirmed both tenant leases and kernel MTUs
still 9000, both DPU host-facing ports 9000, all four uplinks 9050, and GRO
off on both DPU host0 ports. Host-link and OVS CNI race tests also passed.
All 14 lab VMs remain running, the third host/DPU and unrelated Dante VM were
not changed, and the user's existing UI tunnel still returns the expected
HTTP 401 authentication challenge at `/admin/`. No test driver was left
running; captures, snapshots, and logs remain available for inspection.

### Requested three-host VPC demonstration — September 10, 2026

The user requested this before continuing durable MTU work:

1. Provision host 3 into a different VPC.
2. Start an asciinema recording.
3. Demonstrate authenticated SSH between hosts 1/2 in their shared VPC and
   failed tenant-path SSH from host 3; inspect the DPUs' interfaces; use a
   NICo API operation to move host 3 into the shared VPC; then show working
   SSH and the resulting DPU 3 network changes.

Interpretation stated to the user: "2 good VPCs" means hosts 1/2 share one
VPC, with host 3 initially in a separate VPC. No recording, host provisioning,
VPC creation, DPU upgrade, or NICo API mutation has yet been performed for
this request. Only a short-lived lab Keycloak service-account token was
obtained for API reads; it was consumed through curl stdin configuration and
not printed or stored. No hardware-gated secret or Git operation was used.

Read-only findings:

- Installed Spark client/daemon match the previously verified SHA-256; all
  earlier drivers were stopped, build/E2E locks were free, and all 14 VMs
  remain running. The first host-3 `vm shell` check failed because no SSH
  endpoint exists yet. `vm logs` shows successful exact ARM iPXE DHCP/NICo
  boot API access followed by `DPUInitializing/WaitingForNetworkConfig`, then
  fallback to the UEFI shell. This is NOT a proven VPC isolation failure.
- Only hosts 1/2 currently exist as REST Machines/Instances. Host 3's Expected
  Machine (`ec4ed58d-b69d-412f-bd9c-33045b607da0`, serial `020000030004`)
  has no REST machineId yet. The boot API's preliminary host identity is
  `fm100ps27m10rdlv3du4djtjc7613s9s8dfo6tbvi8pml5pkhvred74hqg0`.
- Shared VPC `nico-local-dpf-two-hosts`:
  `ce58858d-d974-454b-8c4a-13a071114fa7`; shared prefix
  `3798c87c-71a7-441f-a8d4-fa857e1cd483` is `10.123.0.0/29`.
  Site `f0fcc31d-3afd-450d-b7d7-cc060f8fb6e8`; image OS
  `d43f52b4-2541-4209-a0b5-ed0609731767`. Both existing instances are Ready.
- DPU 3's Kubernetes node is Ready, but its DPU CR is in `Node Effect` with
  `spec.nodeEffect.hold=true`; no native HBN pod is selected there. It still
  uses BFB `bf-bundle-112e3b8084ba638e09bc04ac6965090445887d479f0e006dbfc6e4fba3b33ca8`
  and flavor `carbide-dpu-flavor-67611e04fde0d41a`. The owning DPUDeployment
  and working DPU 1 use BFB
  `bf-bundle-30075d8bb95f11fd8fe065f86b4bd5438e89e19e10432b62de7323a2329d8ff1`
  and flavor `carbide-dpu-flavor-98050349e02eda9d`. Strategy is OnDelete.
  Bring only DPU 3 through the previously established controlled
  cleanup/re-ingestion/upgrade flow; do not relabel its installed identity,
  forge readiness, bypass native hold validation, or roll hosts 1/2.
- The pinned public REST `APIInstanceUpdateRequest` has no mutable primary
  `vpcId` (`rest-api/api/pkg/api/model/instance.go:1184`). The update handler
  uses the persisted `instance.Vpc` (`handler/instance.go:2475`) and rejects a
  primary physical interface in a different VPC (`handler/instance.go:2917`).
  Thus a normal REST instance update cannot demonstrate the requested
  in-place primary-VPC move in this pinned version. No failing mutation was
  sent merely to reproduce this validation.
- The native site `UpdateInstanceConfig` gRPC operation does accept network
  configuration updates, with full-config read/modify/write and version
  matching. Its controller waits for the new segments and DPU sync before
  releasing old resources. That does not prove an out-of-band site update
  keeps REST/UI ownership consistent. Do NOT silently bypass the REST owner
  or claim a release/reallocation is an in-place move. Resolve this demo
  choice with the user first; no NICo core patch is authorized.

Additional authority required before activation: current-message permission
for native NVUE's configuration-store Git in the HBN containers on these lab
DPUs, `/var/lib/nvue/config` (init/add/native unsigned revision commits/log/
native numbered revision branches and checkout/applied-revision tags,
including native forced tags). This is only its internal configuration
store, not workspace Git, remotes, or access to signing keys. The previous
two-host permission does not carry into this request. Also obtain a scoped
MTU-only CLI exception for host-link-3's existing bridge/two TAPs, as was
explicitly approved for host-links 1/2; do not widen that old exception.

Recording preparation: downloaded the official standalone asciinema 3.2.1
and agg 1.9.0 x86_64-musl binaries to the task scratch directory, verifying
the SHA-256 digests published with their release assets:
`bec9781bc8f297a9d3d74ff60205599507f2abba1183578b8b2f22be4c999214`
and `ddcbf6ca044c8ac3a434dcb9ee89fb9e3be87209982b7c2adb55f782e8f0f390`.
No system-wide package install, Git clone, upload, or recording has occurred.
Use real command output, label idle-time compression, keep API tokens and
private SSH keys out of the cast, and do not edit failed operations into
success. Establish host 3's valid lease/default route/SSH service before the
isolation check so failure cannot be attributed to an unconfigured host.

Evidence/helpers: Spark `/home/devtech1/nico/vpc-demo.A6DBUFa1`; local
`/tmp/vmctl1-vpc-demo.GApcgxT4`. The tmux-dispatch skill supervised the read-only
`vmctl1-vpc-inspect` job; it reported status 0 and its finished session was
inspected and cleaned. Recorder is prepared, but the requested demonstration
remains pending the migration choice and scoped activation permissions.

2026-09-10 — three-host demo authorization and execution:

- User selected normal public REST deallocation/reallocation for host 3's
  VPC transition. Record it honestly as release/reprovision, not an in-place
  VPC edit. Hosts 1/2 and all retained VMs remain out of that mutation scope.
- Current direct authorization permits NVUE's internal configuration-store
  Git operations described above, not workspace/source Git or remote updates.
  The preceding approval also covers DPU 3's controlled upgrade and the
  existing host-link-3 bridge/two TAPs' MTU-only change to 9000.
- Published BFB 30075d8b and adapted flavor 98050349 are already Ready;
  no image rebuild is needed to bring DPU 3 to the current retained baseline.
  Its proxy @3 still runs old binary 569eb32a despite validated c7afb854
  being installed on disk. Restart only proxy @3 before native OnDelete
  replacement, avoiding the previously diagnosed installed-disk boot issue.
- Controlled DPU3 migration passed at approximately 18:46 UTC. New DPU CR
  UID 0a828710-4a61-4c39-8d9e-f16dcff797b6; native release reported 1 released,
  0 deferred/failed. Console proved the DPU installer and new installed OS.
  Hardware-init 88b655e3, HBN adapter 9c6c901c and mlnx-sf ebe2e9ae match
  the working pair. Added the already-validated platform-detect/tmpfiles/FRR
  AppArmor supplements missing from the published BFB, only on DPU3.
  All services became Ready. DPU1/2 UIDs, BFB and flavor were unchanged.
- DPU3 host wire/host-facing representor are 9000, uplink representors 9050,
  host0 GRO off. Exact host-link-3 bridge vmb3b66bcd11ebb and TAPs
  vmt1e04ed786807/vmt4af342e0c051 were validated from runtime topology then
  raised to 9000 under the approved MTU-only exception. Saved definitions
  remain 1500 until a fresh deployment consumes the local config.
- Native DPU3 BGP/EVPN converged on both ToR links without ToR changes;
  VTEP 10.120.0.245, AS4268060432. Native agent reports healthy networking.
- Public REST created isolated VPC 7039d20a-8a13-4810-8c60-c3fca922c07d,
  prefix 0a2994e4-ef03-4e13-b59c-ef8fcdc76471 (10.123.0.8/29), both Ready.
  Derived tenant IP block 7ff3fe7a-91cf-4637-93f1-51c811dcf35f. Hosts1/2's
  instance identities/VPCs/Ready status were unchanged across creation.
  Upgrade and network/VPC preparation jobs exited 0 and were cleaned.
- Host3 allocation waiter is supervised as vmctl1-vpc-allocate3. NICo has
  progressed from DPUInitializing to HostInitializing, including its native
  PT300S lockdown wait. No manual status/clock override or early allocation.
  Recording and actual VPC isolation/transition acceptance are not yet done.
- At 18:54 UTC, native host3 power control failed with HTTP500. BMC logged
  "peer is not authorized", but installed vm diagnostics showed host3
  runtime.phase=cleaning with a timed-out shutdown while UEFI was running.
  The supported `vm kill nico-local-dpf-host-3` completed successfully;
  NICo's own queued power request restarted it. No direct hypervisor/process
  operation, binding rewrite, state-database mutation, or core change.
  Revalidated host-link-3's new TAP ifindex and reapplied only its approved
  9000 MTU. NICo's exact ARM iPXE selected Scout, which downloaded successfully.
- Installed the already-tested current example host-link binary e77c6c2e
  and 9000-MTU host0 network configuration on DPU3 only, preserving its old
  files in /var/tmp/nico-vpc-host-link.ITxxjivZ. No live service restart;
  this prevents future DPU3 boots from restoring the old host0=1500 default.
  Existing published images are unchanged; no parent auto-rebuild assumption.
- Scout discovered host3 as
  fm100hsn340ngdipco18fclndc42u9anf0qqhp3dpn3rmfded29hkuc5ea0. The allocation
  helper attempted REST POST before Machine.status left Initializing and
  received HTTP400 (even allowUnhealthyMachine does not bypass initialization).
  No instance was created. Driver exited22; logs inspected, session cleaned,
  lock confirmed free. Added a bounded Ready gate to the scratch driver;
  tests cover Initializing->Ready, timeout, Error, and existing assignment.
  Native machine validation continued normally (1/1 completed at 18:58).
- After the user's new "continue" message, only read-only native inspection,
  stopped-job cleanup and local helper/plan edits were performed. Renewed
  native NVUE config-store Git authorization was requested before any new
  allocation/reallocation trigger, per the current-message Git rule. No new
  tenant POST, recording, SSH test-key installation or workspace Git occurred.
- Final read-only native check at approximately 19:01 UTC reports host3
  Ready; REST was still Initializing on its most recent poll (inventory-sync
  lag). The corrected helper must wait for public REST Ready before retrying.
  No lab test/allocation driver remains active; both locks are free.
  Removed only this task's temporary nico-local-network-admin Pod and client
  certificate Secret from nico-system. Credentials can be freshly reissued
  through the existing lab Vault role if further native admin access is needed.
  All VMs, existing instances, isolated VPC, logs and UI tunnel are retained.
- New explicit NVUE config-store authorization received. Reverified Spark's
  matching installed client/daemon hash and free driver locks. Corrected
  allocation succeeded at 19:04:11 UTC: host3 isolated instance
  b799717d-5679-450c-ad84-ebd7edff3c61, tenant IP10.123.0.9/31, gateway10.123.0.8.
- The retained embedded host imager still has the known omitted-image_disk
  bug. vm shell could not connect to its vsock SSH endpoint. Used the
  supported vm machine console, verified writable20GiB vda/read-only vdb,
  and restored the missing temporary PXE publication of validated example
  installer ad6531b3. First curl was404 and made no installer change; after
  publication the checksum passed and only disk-imaging.service was restarted.
  Closed the root console afterward. No native source or boot-selection bypass.
- Installed tenant OS has native DHCP9000, tenant BGP/SSH active, and actual
  FMDS instance ID b799717d. Cloud-init phone-home returned200 at19:11:03;
  native FMDS logged successful notification for the exact host3 machine ID.
  Native host was Assigned/Ready before REST's next inventory update. REST
  became Ready/BootCompleted at19:15:43, without status writes or another
  phone-home. Allocation driver exited0 and was inspected/cleaned.
- Supervised vmctl1-vpc-demo-preflight now verifies source-bound SSH and VPC
  isolation before recording. Prepared actual release/reallocate demo driver,
  guarded console installer supplement for the second install, and native
  DPU interface/VRF/BGP views. No completed recording or isolation result yet.
  Temporary native admin Pod/certificate reissued for diagnostics; clean them
  after this demonstration. Current certificate expires Sep11 01:15 UTC.
- The preflight failed before installing demo keys: hosts1/2 had entered
  lifecycle cleanup. The user subsequently confirmed an accidental separate
  test and stopped it. Do not attribute those reboots/deallocations to
  unsolicited NICo reconciliation. REST now retains only host3's isolated
  instance; the original shared VPC and IP allocation remain, but the other
  test also requested deletion of its 10.123.0.0/29 VPC prefix.
- User explicitly requested reallocation and testing, then confirmed restoring
  hosts1/2 from their existing definitions. Verified all old remote test panes
  are dead, both locks free, and installed client matches live daemon SHA
  8134a201. Cleaned the failed local demo session after inspecting its log.
  The attempted demo exited at its three-Ready-instances precondition, before
  any release/reallocation or connectivity operation; it was not a recording.
- Supervised vmctl1-vpc-restore-pair waits for native prefix deletion, restores
  the same /29 from the retained IP allocation, then allocates hosts1/2 using
  their original machines, VPC, OS and phone-home settings. Both native
  managed hosts are Ready. Host2's former network segment drained and was
  removed normally; parent prefix has its own drain period. No status writes,
  core changes, stack rebuilds, or workspace Git operations.
- New shared prefix 30da6ec4-3788-4491-bad0-b81dd78f18f5 became REST Ready
  at19:36:41 UTC. Both allocations succeeded: host1 instance6a0b77f3-1a85-
  4ff8-ad26-06ec77ba600f, host2 instance7241a9bf-b11f-474a-88ea-25c4364e5bea.
  Native assigned addresses are again10.123.0.1 and10.123.0.3. Monitor their
  normal boot/install/phone-home flow; host1's retained imager hit the known
  omitted-image_disk error at19:38:20. Use the already-validated example
  installer through the supported console, recording the actual intervention.
- User changed the requested recording baseline: host3 should be UNALLOCATED
  at its start. Finish restoring the working pair, release host3 and let
  normal cleanup complete before recording. Revised demonstration: show the
  working pair and unallocated third host, allocate host3 into isolated VPC,
  show failed cross-VPC SSH and native DPU state, then REST release/reallocate
  host3 into the shared VPC and show successful SSH/native DPU changes.
  Recording has not started. Preserve original timings; label compressed idle
  playback honestly. Update helpers to use new prefix/instance IDs dynamically.
- Console automation initially stopped before replacing the installer because
  the known error was absent from that unit's journal; verify it through the
  supported vm logs output instead. A second guard rejected padded lsblk RO
  output: inspection proved vda is a writable20GiB disk, vdb a read-only2MiB
  config drive, and the raw RO bytes were20 30 0a (space,0,newline). Changed
  numeric checks to lsblk raw output. Both guarded installer supplements then
  passed SHA verification and restarted successfully. Prior failed helpers
  were inspected and cleaned; no disk writes happened during failed guards.
- Both restored tenant OSes now have cloud-init done, active SSH, correct /31
  leases/default routes and native Instance Ready/ConfigsSynced. Revalidated
  current host-link1/2 runtime endpoints after their power cycles and applied
  the already-authorized MTU9000 capacity. Source-bound DF ping with8972-byte
  payload (9000-byte IP packet) passed3/3 both directions with zero loss.
  Public REST remains Provisioning until inventory catches up; the restoration
  waiter still owns the one lab-driver lock. Recording has not begun.
- REST marked both restored instances Ready at19:48:36; restoration driver
  exited0 and was cleaned. Source-bound authenticated SSH1->2 and2->1 then
  passed, verified tenant interface enp0s4 and pinned host keys. The supervised
  pair SSH job exited0 and was cleaned; its guest-local temporary keys remain
  for recording. No private key left its guest.
- Released only host3's isolated instance b799717d at19:48:56 to establish
  the requested unallocated baseline. Supervised vmctl1-vpc-release3-baseline
  is waiting for normal cleanup/REST Ready. A transient vm logs missing-QMP
  diagnostic corresponded to host3 being stopped during NICo's PowerCycle;
  vm inspect confirmed stopped/no runtime, not corrupt state. Do not recreate
  the VM based on that diagnostic. Hosts1/2 stay assigned and Ready.
- Host3 cleanup later hit the known vm shutdown timeout while leaving firmware;
  native ForceRestart failed and runtime stayed cleaning. Supported vm kill
  completed before the user's "don't vm kill yet" arrived; reported that
  immediately and paused. User then said "no sweat, lets continue".
- On resume, host3 was stopped and NICo was waiting in BootingWithDiscoveryImage.
  A direct vm start booted the retained tenant disk, not Scout. Do not use that
  shortcut for a recovery requiring BMC boot-order application. Read-only
  Redfish inspection proved HPE System1 has persistent Boot0000 (network/MAC
  02:00:00:03:00:02) before Boot0001 (disk). The BMC callback reapplies this
  order before a power action. A guarded Redfish ForceRestart through host-bmc3
  succeeded at approximately20:02:50; its supervised job exited0 and was cleaned.
  New runtime jgkBj1hsvwAX1LjJ0MTvlQ PXE booted via NICo, firmware lease
  192.168.49.7, and Scout registered/connected to NICo's stream by20:03:40.
  No boot API bypass, disk rewrite, binding change or core patch.
- Host3 native cleanup/validation completed and its instance disappeared from
  REST at20:06:32. Public Machine stayed InUse with instanceId=null and stale
  BootingWithDiscoveryImage metadata until20:12:49. The20-minute release watcher
  timed out during that lag, exited1 and was inspected/cleaned; a read-only
  readiness waiter then observed Ready and exited0. No second DELETE or state
  override was used. The exact baseline is now two shared-VPC Ready instances
  and an unallocated Ready host3.
- Starting supervised vmctl1-vpc-record with local asciinema, raw original
  timestamps and idle playback cap2s. Artifact target is
  /tmp/vmctl1-vpc-demo.GApcgxT4/nico-vpc-demo.cast. Revised driver starts with
  host3 unallocated, proves pair SSH, allocates isolated3, checks isolation,
  shows native DPUs, releases/reallocates3 into shared VPC and verifies SSH.
  Any necessary operator recovery must be explicitly noted in the recording;
  the driver consumes notes from its uniquely created record-notes directory.
- Live recording passed the starting unallocated-host3 check and SSH1->2/2->1,
  then REST allocated isolated instance fa775ad8-84d8-4999-9178-3dfd7dabc439.
  Native configuration synced and selected10.123.0.11/31 (gateway10.123.0.10),
  so tests must use the actual lease, not assume reuse of10.123.0.9. The driver
  already derives tenant addresses and gateway dynamically. The corrected
  console installer helper ran successfully inside the recorded flow around
  20:15:30, verified ad6531b3 and restarted only disk-imaging.service; the
  resulting installed OS is booting. No new operator power recovery has been
  needed since the recording began. Recording remains live, not a completed
  isolation/transition result yet.
- Isolated host3 installed OS has active SSH,10.123.0.11/31 and native
  Instance Ready/ConfigsSynced after phone-home. cloud-init returns status2
  (degraded done), with no fatal errors: two "Metadata 'network' key not
  valid: None" warnings and "tries is not an integer, using10 instead".
  These are real retained-image/config papercuts, not a failed phone-home;
  record them for the later durable-config/fresh-build validation. Do not
  describe this manually supplemented existing deployment as clean-build proof.
- Recording passed authenticated SSH3->3 on its actual10.123.0.11 lease,
  then verified network-layer isolation for3->1,3->2 and1->3 (No route to
  host, not authentication rejection). Captured native DPU1/2/3 interfaces,
  VRFs, VNIs and BGP; DPU3's isolated VNI is62095. REST DELETE of only
  fa775ad8-84d8-4999-9178-3dfd7dabc439 was accepted at20:20:22 UTC.
- Recorded release again reached NICo's boot API before its PowerCycle grace
  completed: exact ARM iPXE DHCP and API call succeeded, but API returned
  invalid HostPlatformConfiguration/PowerCycle state. Firmware fell through
  to later boot options. Monitoring native recovery before any intervention;
  hosts1/2 retain their Ready instances. This is not an AAVMF/SNP failure.
- Correction after monitoring the recorded release: native recovery succeeded
  without manual power intervention. The isolated instance disappeared from
  REST at20:30:36; the new runtime started20:30:51, Scout registered and
  connected to its NICo stream, and managed-host was Ready by20:33. The
  earlier invalid-state boot response was transient, distinct from the
  imager's missing-image_disk failure. Public Machine inventory still lagged.
  User objected to the diagnostic note inserted into the recording; do not
  add further diagnostic narration to the demo. Preserve raw capture and
  exclude this gratuitous annotation from any explicitly edited demo copy.
- Recorded REST release completed and host3 was reallocated into the shared
  VPC at20:33:47 as666a804c-9c12-439b-8cf0-69d2df139f39. Native assigned
  10.123.0.5/31, gateway10.123.0.4. The retained imager independently hit its
  known missing-image_disk issue; the existing recorded installer supplement
  passed ad6531b3 SHA verification. No manual power recovery was needed.
- Native shared instance became Ready/ConfigsSynced and tenant SSH/BGP were
  active. Public inventory lagged until20:39:39, when the recorded driver
  proceeded. Source-bound SSH3->1,1->3,3->2,2->3 and1->2 all passed. Native
  HBN on DPU3 changed from isolated VNI62095/vlan4043_l3/gateway10.123.0.10
  to shared VNI62065/vlan4024_l3/gateway10.123.0.4; both fabric BGP peers and
  its new tenant BGP peer were established. Hosts1/2's instance identities,
  VPC/prefix and tenant addresses matched the start snapshot exactly.
- Recording completed with exit0 at approximately20:41 UTC. All three guest
  authorized_keys files passed their original SHA check after removal of the
  temporary demo SSH keys. Original cast remains
  /tmp/vmctl1-vpc-demo.GApcgxT4/nico-vpc-demo.cast. Export an explicitly edited
  viewing copy removing only the unsolicited annotation at720.96725s; preserve
  all actual command output, recorded installer interventions and timestamps.
  Idle playback may be compressed. This is successful existing-stack demo
  evidence; durable-config/clean-build validation remains a separate next step.
- Final independent verification passed: all three REST instances Ready in
  shared VPC, all temporary guest SSH directories removed, original
  authorized_keys hashes restored, shared VNI62065 present and isolated
  VNI62095 absent from DPU3's captured final view. Recording contains eight
  authenticated SSH passes and three expected network-isolation passes.
- Initial annotated-only viewing export completed before the user's next
  edit request; treat that MP4/GIF as a draft. User requested faster long
  stretches and removal of the imager hacks from the presentation. Prepared
  nico-vpc-demo-review-v2.cast without exporting another video: remove the
  four installer-repair messages and one unsolicited boot diagnostic note;
  shorten isolated allocation, release and shared allocation to12s each;
  cap other idle gaps at1.5s with3s SSH result and4s VNI reading holds.
  Revised cast duration154.21815s versus raw1668.588288s. All other output is
  unchanged except the intro explicitly identifying the edited presentation.
  Both repair interventions remain documented in the preserved original cast.
  Raw SHA256ea0fb35c86c2cf3f5a433b58c3d5d8207d8e6e89960249e2e13bc890aa3824dc;
  review SHA256fea5691ac9e2e34396fe35e293c2969628683e004e18f0f7397deeb9a6f0b583.
