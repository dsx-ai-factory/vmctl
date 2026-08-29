<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Local NICo 12-VM PXE lab

This example connects a local `vm` stack to the NICo control plane already
running on the host. It creates exactly 12 VMs: three systems, each represented
by a host, a DPU, a host BMC, and a DPU BMC.

There are five managed L2 networks:

- `bmc-admin` carries Redfish, BMC DHCP, host discovery DHCP, DPU admin DHCP,
  and DPU PXE traffic;
- `fabric` connects the three DPU fabric ports to the NICo API;
- `host-link-1`, `host-link-2`, and `host-link-3` are private point-to-point
  links connecting each host VM only to its paired DPU host-facing port.

All five networks are exported to host Linux bridges. NICo joins `bmc-admin`
and `fabric` through Multus. The three host-link bridges are deliberately
host-visible but have no NICo pod attachment: NICo controls those paths through
the paired DPUs rather than terminating them in a control-plane pod.

Each host-link bridge models one physical host/DPU cable. Host addresses live
directly on `host0`; there is no shared bridge on which host traffic can bypass
its DPU. Each host also has an `admin0` NIC on `bmc-admin` solely for NICo DHCP
and discovery. These wiring-only bridges do not consume or rewrite VLAN tags.
The real DPU agent and NICo-managed OVS state remain solely responsible for
tenant VLAN/VNI behavior.

## What really runs, and what is fake

The BMC VMs run NVIDIA's public `bmc-mock` Redfish simulator from the exact
commit and readable downstream firmware patch owned under
[`library/bmc/bmc-mock`](../../library/bmc/bmc-mock). The DPU VMs run the real
ARM64 `forge-scout` binary plus `dpu-agent` and `forge-dhcp-server` containers
built from the pinned NICo source. Hosts and BMCs remain native x86_64/KVM
guests. Each DPU is an arm64
guest under QEMU TCG, matching the architecture NICo expects from a real
BlueField while keeping the lab usable on an x86_64 workstation.

The DPU guest is a child of [`library/dpu`](../../library/dpu). That reusable
layer owns the NICo agent launcher units, their writable HBN layout, and the two
compiled QEMU hardware-boundary shims. The local child adds only the live site
trust anchor, NICo-local defaults, and first-boot topology discovery. The real
agent and DHCP payloads remain NICo-owned OCI images selected through the
child's build inputs and pulled by the library-owned units.

That single-workstation TCG path favors portability, not performance. The
preferred heterogeneous-lab model places arm64 workloads on an arm64 host and
x86_64 workloads on an amd64 host, then pairs only the networks that should be
guest-transparent across them. This example does not yet provide split-host
stacks or automate that placement.
The simulated boundaries are below the production NICo services:

- the in-tree [`nvue` shim](../../library/dpu/shims/nvue) provides
  `nico-hardware-shim`, which implements the HTTPS NVUE calls the agent expects;
- the independent in-tree [`flint` shim](../../library/dpu/shims/flint) provides
  `nico-flint`, installed as `flint`, for the minimum BlueField firmware VPD
  unavailable from generic QEMU;
- the real NICo `forge-dpu-agent` init-container inventories the arm64 guest
  and prepares the agent's persisted hardware snapshot before the ordinary
  agent process enrolls and reconciles the DPU;
- the official ARM64 `forge-scout` performs NICo's controller-selected DPU
  discovery action and reports `DiscoveryCompleted` before that agent starts;
- the reusable [`library/bmc`](../../library/bmc) layer packages the `bmc-mock`
  service, its exact public source pin and small firmware-configuration patch,
  and a narrow Go virsh shim that calls the repository-built `vm daemon` over
  host vsock; the daemon authenticates each BMC by its kernel-reported CID and
  resolves the paired host or DPU from a durable `power_target` binding;
- Open vSwitch stands in for HBN and an ASIC dataplane;
- a DPU-image tmpfiles declaration supplies the real agent's writable
  `/var/lib/hbn` file layout;
- QEMU SMBIOS supplies product identity and serials, while the image first boot
  discovers each managed NIC beneath its stable PCI slot, including the
  intermediate virtio device, and reads the MAC from the guest kernel;
- a small NoCloud environment carries only per-machine topology that cannot be
  inferred locally.

One externally owned VM-lab adapter remains around those production
components: the host lifecycle reporter. It is not HBN hardware and is
intentionally not part of the NVUE or flint shims. The BMC boundary is owned by
`library/bmc`: `bmc-mock` supplies the production Redfish behavior and the
image-only Go shim translates its bounded power commands to vm's existing
guest protocol. A clean build therefore needs only the host adapter's binary
and unit as explicit Packer inputs.

The DPU uses NICo's production Scout and agent bootstrap instead of an
example-owned enrollment binary. Before building the image, `run.sh` exports
the public site root from the live `cert-manager/site-root` Secret and builds
the official ARM64 Scout from the same pinned NICo source as the agent. On
first boot, a one-shot service supplies Scout with that root and NICo's
machine-interface ID, executes the controller-selected action, and must
succeed before the agent unit can start. The agent init-container then runs
with the same trust anchor and real guest hardware mounts, persists its
hardware snapshot, and the ordinary unmodified agent registers the DPU and
receives its Core-issued machine certificate. From that point, reconciliation
crosses the real NICo API boundary; only NVUE, hardware, and dataplane effects
are simulated.

`vm` passes each DPU's `Nvidia` manufacturer, `BlueField-3 DPU` product name,
and modeled `MT...` product serial through QEMU SMBIOS. The agent init-container
uses the guest's real arm64 architecture plus its BlueField board name to
classify it as a DPU. The manufacturer enables BlueField VPD collection through
the small modeled `flint` resource. The product normalizes the board and
chassis serials, and all three serial values derive the same stable DPU identity
that NICo Site Explorer predicted from Redfish. This needs no agent or
controller patch, platform override, or discovery proxy. The real agent
inventories the QEMU devices; the synthetic BF3 compatibility inventory
remains an explicit agent-side input for firmware readiness after the
behavioral DPU OS starts.

The generated agent configuration sets HBN `skip-reload = true`: the real
agent still emits the same NVUE requests but does not invoke BlueField
`supervisorctl`/`crictl` reload paths that have no physical HBN process behind
them in this VM. Instead, the agent sends DHCP configuration and reloads over
gRPC to the real `forge-dhcp-server`. OVS exposes one internal `pf0hpf_if` port
so that server can answer only its paired host's DHCP broadcasts.

The host discovery boundary is intentionally smaller than a production
discovery image, which inventories GPUs, TPMs, firmware, disks, and PCIe
topology. These QEMU hosts have none of that hardware. The Go command reports
only their real lab MAC and stable chassis serial, and uses NICo's actual
`DiscoverMachine`, Core-issued certificate, and `ForgeAgentControl` lifecycle.
When Core requests `RESET`, it reports `CleanupMachineCompleted` with physical
media steps safely skipped for the disposable qcow guest; when Core requests
`DISCOVERY`, it reports `DiscoveryCompleted`. An actual host VM boot reports
`RebootCompleted` once. The same boundary reports hardware validation
successful because the lab has no physical TPM, GPU, disk, or PCIe devices to
validate. Runtime markers under `/run` make those acknowledgements bounded.
The Go service restores `host0` after every boot and adds a per-host static
admin fallback (`192.168.49.241` through `.243`) after registration. NICo
intentionally refuses admin DHCP for a MAC that owns an Instance, so this
fallback preserves the mTLS path needed for the reboot report without changing
NICo. The service never creates its own Machine or interface ID, and it never
chooses NICo's next state.

A production host Scout image is a NICo boot artifact, not a VM image-library
artifact. NICo's release and deployment path builds, versions, selects, and
serves Scout; a physical host or host VM only supplies PXE-capable firmware and
consumes the selected artifact. This local example does not boot its host VMs
through the production Scout image: its deliberately smaller host lifecycle
adapter runs from the disk image described above. The `scout.efi` name used by
the blank-DPU installer below is only an AAVMF compatibility alias for
`qcow-imager.efi`, not the host Scout payload.

Each DPU has static VXLAN peers for the other two fabric addresses. This small
full mesh replaces underlay peer discovery/BGP in the three-node lab. NICo
remains authoritative for the tunnel key: the Go projector accepts either an
access VLAN/VNI mapping or, as used by this FNN example, the host VRF's EVPN
VNI. Hosts on different VPCs therefore cannot join each other's L2 domain.

The image treats the explicit registry in `NICO_DPU_AGENT_IMAGE` as an insecure
Podman registry, which is appropriate only for this host-local HTTP registry.
The real agent reaches NICo's TLS gRPC listener at
`https://carbide-api.forge:1079`, whose `10.120.0.176` address is directly
connected through `fabric0`. The DPU image supplies static lab-only
`.forge` host aliases; in particular, `carbide-pxe.forge` resolves to the
local PXE address, `192.168.49.201`, which the PXE pod owns directly on the
host-exported bridge while NICo is attached. The Go shim
does not run a DNS server or manage routes.

## How the PXE trick works

Yes, the behavioral DPU qcow can be provisioned through NICo PXE, but a qcow is
not itself a UEFI network-boot program. The example builds a small artifact
chain:

1. `vm` builds a blank 12 GiB arm64 DPU target with AAVMF and a virtio NIC.
   AAVMF falls through from the empty disk to its network boot device; QEMU's
   x86-only legacy `-boot once` device list is deliberately not used for ARM.
2. `vm` builds the reusable ARM64 `library/dpu` layer and then the thin
   NICo-local behavioral child qcow.
3. `build-pxe-artifacts.sh` uses `vm image export` to obtain and verify the
   complete immutable QCOW chain, preserving its canonical relative backing
   paths. It then builds NICo's existing `qcow-imager-aarch64` UKI profile,
   whose installer is pinned to the top-layer URL and SHA-256 digest.
4. The artifact container publishes every exported QCOW layer, the UKI as both
   `qcow-imager.efi` and `scout.efi`, and the example's small read-only Go TFTP
   server. For a blank
   target, the lab relay supplies the PXE pod's direct Multus address,
   `192.168.49.231`, and `scout.efi` to AAVMF's legacy PXE client. The TFTP
   sidecar transfers the UKI directly. This avoids carrying the firmware PXE
   loader's EFI initrd registration through a second iPXE executable, which
   systemd-stub rejects as already started.
   The UKI verifies the remote top layer as a stream and then uses HTTP byte
   ranges to convert the complete relative-backing chain directly onto
   `/dev/vda`. The two-pass flow preserves the pinned top-layer digest without
   storing the multi-gigabyte image chain in the installer's RAM-backed root
   filesystem. The UKI explicitly includes
   Ubuntu's `qemu-block-extra` package, which provides the HTTP block driver.
   The example replaces the stock imager's all-Ethernet DHCP match with the
   three fixed synthetic DPU admin MACs. This keeps `network-online.target`
   from waiting on the deliberately unnumbered fabric and host-link
   interfaces. The profile's `disk-imaging.service` starts the imager after
   `network-online.target`, sends progress and failures to the serial console,
   and reboots only after the write and partition-table verification succeed.
5. The installer reboots. AAVMF now finds the flashed EFI disk before falling
   through to network, and the behavioral image consumes the still-attached
   NoCloud seed. On first boot it requests NICo's generated cloud-init
   user-data through the PXE endpoint, using the DPU admin address that NICo
   assigned. The image extracts the unique `--machine-interface-id` from that
   response and writes it as `[machine].interface-id` in the real agent
   configuration. This preserves DANTE's NICo-issued interface-identity
   contract while keeping the example's behavioral first-boot setup. It then
   runs the real DPU agent init-container and starts the hardware shim, DHCP
   server, and ordinary agent process.

That `scout.efi` alias is exclusively a blank-DPU installer. The DHCP relay
keeps a separate allowlist for its three `…:00:03` DPU MACs, so a host
`…:00:02` DHCP client can never receive the qcow-imager override. Hosts boot
their ordinary node disks and run the Go discovery boundary there.

`attach-nico.sh` injects the artifacts into the existing `nico-pxe` deployment
under `/forge-boot-artifacts/blobs/internal/aarch64`, attaches that pod to the
isolated admin L2 at `192.168.49.231`, and serves TFTP directly from that
address. It also attaches `192.168.49.201/32` directly to that pod for HTTP and
temporarily changes the chart's PXE services to `ClusterIP`; `detach-nico.sh`
restores those services to `LoadBalancer`. The script sets
`CARBIDE_STATIC_PXE_URL=http://192.168.49.201:8080`, so NICo-generated boot
scripts fetch `scout.efi` through that direct address. It also places these
top-level values into both site-config compatibility copies and restarts the
NICo API:

```toml
x86_pxe_boot_url_override = "http://192.168.49.201:8080/public/blobs/internal/x86_64/ipxe.efi"
arm_pxe_boot_url_override = "http://192.168.49.201:8080/public/blobs/internal/aarch64/scout.efi"
initial_dpu_agent_upgrade_policy = "off"
tpm_required = false
```

The site override remains useful to ordinary NICo clients. Blank DPU targets
need the factory-style initialization built into `forge-dpu-agent` because
NICo correctly assumes an agent already exists. The image mounts the live site
root and invokes the agent's init-container before starting the normal agent.
Separately, before the agent reports hardware, NICo's state-specific iPXE
script cannot yet advance through platform configuration. The DHCP relay
therefore fills only a missing bootfile. For AAVMF it also supplies the standard TFTP
server-name option alongside `next-server`. NICo's blank-DPU reply includes a
PXE discovery-control option that means local boot; when the relay supplies the
otherwise-missing bootfile, it removes that PXE menu classification so AAVMF
treats the reply as ordinary DHCP-with-bootfile instead of cancelling before
TFTP. AAVMF receives `scout.efi` directly over TFTP. Disabling initial agent
upgrade prevents NICo from
replacing the deliberately pinned lab agent image.
The qcow-imager waits for `network-online.target`; with the current generic
UKI this takes about two minutes before the streamed verification begins.
TFTP stays on the PXE pod's direct `.231` Multus address because the server
correctly chooses a new UDP transfer ID for each file; exposing only UDP/69
through a Kubernetes Service would not preserve that return path.
The same UKI remains available over HTTP on `.201` for HTTP-capable firmware.
Secure Boot is not enabled in this example. Install the native and
cross-architecture QEMU dependencies
through `vm` before building:

```sh
sudo vm host deps --install --build-tools
```

## Address plan and NIC order

The checked-in values match the local NICo deployment:

| Plane | CIDR | NICo attachment |
|---|---|---|
| Admin on `bmc-admin` | `192.168.49.0/24` | gateway/relay `192.168.49.1`, DHCP `192.168.49.200`, PXE HTTP direct address `192.168.49.201`, SSH-console VIP `192.168.49.202`, PXE TFTP/diagnostic address `192.168.49.231` |
| BMC underlay on `bmc-admin` | `192.168.50.0/24` | gateway/relay `192.168.50.1`, API `192.168.50.176`, DHCP return address `192.168.50.200`, BMC proxy `192.168.50.210` |
| Host admin on `bmc-admin` | `192.168.49.0/24` | gateway/relay `192.168.49.1`, PXE `192.168.49.201`, and Core's return-path address `192.168.49.176` |
| Fabric | `10.120.0.0/24` | DPUs `.21`-`.23`, API `.176` |
| Private host links | `10.123.0.0/24` | hosts `.11`-`.13`, each connected only to its paired DPU |

Each host declares `bmc-admin` first and its private `host-link-N` second. Its
deterministic admin MAC `02:00:00:<pair>:00:02` is the same interface exposed
by the paired host's generated `bmc-mock` profile. The host runs DHCP continuously until
Site Explorer has created that predicted interface, then obtains the real NICo
lease and PXE user-data identity.

Each DPU declares its NICs in the order `bmc-admin`, `fabric`, then its matching
`host-link-N`. The first NIC is intentional: AAVMF PXE boots the admin MAC that
NICo later uses for DPU identity. The local DHCP relay classifies the three DPU
admin MACs into the admin subnet and the six BMC MACs into the BMC-underlay
subnet using DHCP Option 82 link-selection. It proxies DHCP server identifier
option 54 through the stable `.49.1` or `.50.1` relay address so UEFI's unicast
DHCPREQUEST cannot bypass link selection. It also removes Kea's echoed option
82 before forwarding a reply downstream, as required for firmware clients;
each new client packet gets a fresh link-selection option on the upstream copy.

`vm.yaml` deliberately contains only 21 guest-environment entries. Each host
receives its dataplane address and post-registration admin fallback. Each DPU
receives its factory MAC, fabric address, and explicit fabric peers. Every BMC
gets its mock instance index from SMBIOS; a host BMC receives the host MAC it
must report through Redfish, while a DPU BMC receives its Redfish system ID.
Those are cross-machine or topology inputs; deriving them would hide wiring
assumptions in shell arithmetic.

Everything stable is image-owned. The node image contains the NICo Core and PXE
endpoints. The DPU image contains its control mode, admin subnet, NICo service
addresses, disposable NVUE credential, and pinned agent/container image
references. The BMC image contains its mock image reference and Redfish power
port. First boot combines those defaults with SMBIOS and PCI inventory, then
writes the complete environment consumed by the installed services. In agent
mode, the environment also records the machine-interface UUID resolved from
NICo's cloud-init response before the agent starts. Runtime NoCloud values
still override image defaults when deliberately supplied.

There is one intentionally lab-only compatibility behavior in that relay.
AAVMF's selecting-phase DHCPREQUEST may omit the vendor and architecture fields
that this NICo DHCP hook uses while resolving relay link-selection, and adds a
bogus legacy name-server option. The relay removes that option and restores
the exact options 60 and 93 cached from the client's preceding discovery.
NICo then processes the real request and remains the source of the ACK, lease,
and boot configuration.

A real DPU reaches NICo with a factory agent already running. These targets
start with blank disks, so NICo correctly leaves them in `dpunotready.init`
and its ACK has no bootfile. For only the three declared DPU admin MACs, the
relay fills a missing option 67 in both OFFER and ACK. An HTTP-capable firmware
receives the direct `scout.efi` URL; AAVMF's legacy PXE client receives
option 66 plus next-server `192.168.49.231` and `scout.efi`, which the Go TFTP
sidecar serves directly. The
relay never replaces a bootfile supplied by NICo and removes PXE vendor options
43/60 only for that injected legacy-AAVMF response. This one-time bridge gets the behavioral
image onto disk so its real `dpu-agent` can satisfy the normal state machine
afterward.

NICo must already have the following site configuration. The example checks
these values but does not invent a replacement site:

```toml
allow_insecure_discovery = true
tpm_required = false

[networks.admin]
type = "admin"
prefix = "192.168.49.0/24"
gateway = "192.168.49.1"
mtu = 1500
reserve_first = 5

[networks.nico-local-bmc-underlay]
type = "underlay"
prefix = "192.168.50.0/24"
gateway = "192.168.50.1"
mtu = 1500
reserve_first = 5
```

`allow_insecure_discovery` lets the Go host-discovery boundary present the
real NICo-issued interface UUID even though the QEMU host address is reached
through the lab relay. `tpm_required = false` is NICo's testing-only bypass for
these TPM-less host VMs. DPU and host enrollment still use NICo's CA and mTLS;
neither setting belongs in a production site.

## Requirements

The host needs Linux/KVM for the x86 guests, TCG for the emulated ARM DPU
guests, OVMF at `/usr/share/ovmf/OVMF.fd`, AAVMF at
`/usr/share/AAVMF`, `qemu-system-aarch64`, Packer 1.14 or
newer, Docker Buildx, a registry on host port 5000, MicroK8s, Multus, Go, Rust,
`jq`, `just`, `make`, and roughly 20 GiB of available RAM. The two Go DPU shims
are maintained in this repository under `library/dpu/shims`; no sibling shim
checkout is required. The NICo source tree is still required for its mkosi
qcow-imager profile and agent packaging files. `bmc-mock` is fetched from the
separately pinned public commit and archive digest in `library/bmc/bmc-mock`.
If that checkout has unpopulated vendor submodules, the artifact builder uses
a populated sibling `infra-controller` checkout, or the path named by
`NICO_LOCAL_PXE_VENDOR_SOURCE`, for the mkosi tool tree only.
The qcow-imager is built in a short-lived privileged Docker container, matching
NICo's own documented PXE build model; the container mounts only the two source
trees read-only plus dedicated artifact/cache directories. Its prepared tool
image is cached locally as `nico-local-pxe-builder:nico-local` after the first
run.

Host network export and bridge creation require `sudo`/`CAP_NET_ADMIN`. On an
Ubuntu host, install the dependencies and repository-built binary at the
AppArmor-authorized path once if needed:

```sh
just install-host
```

## Build, start, export, and attach

The orchestration path builds the NICo containers, VM images, and PXE artifact
container, starts 12 VMs, exports five bridges, attaches NICo, and performs the
pre-provision checks. Clean image builds also require explicit paths for the
two VM-lab adapters described above:

```sh
VM_BIN=vm \
  ./examples/nico-local/run.sh \
  /home/awrenn/Projects/infra-controller-dante-lab
```

The first run is intentionally substantial: it builds the AMD64 Ubuntu root,
the reusable BMC layer, the ARM Ubuntu root, the reusable DPU layer, the thin
NICo-local children, a qcow-imager UKI, and several containers. The reusable
BMC and DPU builds compile their Go shims.
Finished
artifacts are reused where possible. Cross-build the two DPU container binaries
from the same NICo checkout supplied to `run.sh`, using NICo's supported
cross-build container:

```sh
./examples/nico-local/build-arm64-nico.sh \
  /home/awrenn/Projects/infra-controller-dante-lab
```

The individual example commands are:

```sh
./examples/nico-local/build-bmc-mock.sh
./examples/nico-local/build-arm64-nico.sh /path/to/infra-controller
./examples/nico-local/build-dpu-agent.sh /path/to/infra-controller
./examples/nico-local/build-dhcp-server.sh /path/to/infra-controller

export PKR_VAR_nico_host_discovery_binary=/path/to/x86_64/nico-host-discovery
export PKR_VAR_nico_host_discovery_service=/path/to/nico-host-discovery.service

install -d -m 0700 .state/nico-local-inputs
kubectl -n cert-manager get secret site-root \
  -o 'go-template={{index .data "tls.crt" | base64decode}}' \
  >.state/nico-local-inputs/forge-root.pem
openssl x509 -in .state/nico-local-inputs/forge-root.pem -checkend 0 -noout
export PKR_VAR_nico_forge_root_ca=.state/nico-local-inputs/forge-root.pem
export PKR_VAR_nico_scout_binary=/path/to/infra-controller/target-arm64-local/aarch64-unknown-linux-gnu/release/forge-scout

export NICO_LOCAL_BMC_IMAGE=10.0.2.2:5000/nico/bmc-mock:nico-local-cefabca687c5-vm1
export NICO_LOCAL_DPU_AGENT_IMAGE=10.0.2.2:5000/nico/forge-dpu-agent:nico-local
export NICO_LOCAL_DHCP_SERVER_IMAGE=10.0.2.2:5000/nico/forge-dhcp-server:nico-local
export PKR_VAR_nico_bmc_image="$NICO_LOCAL_BMC_IMAGE"
export PKR_VAR_nico_dpu_bmc_firmware=BF-25.10-20
export PKR_VAR_nico_dpu_uefi_firmware=4.13.2-12-g943a91640d
export PKR_VAR_nico_dpu_cec_firmware=00.02.0195.0000_n02
export PKR_VAR_nico_dpu_nic_firmware=32.47.2682
export PKR_VAR_nico_dpu_agent_image="$NICO_LOCAL_DPU_AGENT_IMAGE"
export PKR_VAR_nico_dhcp_server_image="$NICO_LOCAL_DHCP_SERVER_IMAGE"
vm setup
vm --state-dir .state image build -t library/ubuntu-26.04-amd64 \
  library/roots/ubuntu-26.04-amd64/build
vm --state-dir .state image build -t library/bmc library/bmc/build
vm --state-dir .state image build -t library/ubuntu-26.04-arm64 \
  library/roots/ubuntu-26.04-arm64/build
vm --state-dir .state image build -t library/dpu library/dpu/build
vm --state-dir .state image build -t nico-local/dpu-os \
  examples/nico-local/dpu
vm --state-dir .state stack build -f examples/nico-local/vm.yaml

./examples/nico-local/build-pxe-artifacts.sh /path/to/infra-controller
vm --state-dir .state stack up -f examples/nico-local/vm.yaml
VM_BIN=vm ./examples/nico-local/start-power-controller.sh
VM_BIN=vm ./examples/nico-local/export-networks.sh
sudo microk8s enable multus
./examples/nico-local/attach-nico.sh
VM_BIN=vm ./examples/nico-local/verify.sh
```

Prove both Redfish power paths against real paired QEMU processes (the first
form defaults to a host and also verifies NICo's `RebootCompleted` RPC):

```sh
VM_BIN=vm ./examples/nico-local/verify-power-control.sh 1
VM_BIN=vm ./examples/nico-local/verify-power-control.sh 1 dpu
```

After changing the reusable BMC shim or service, rebuild `library/bmc` and
`nico-local/bmc`, then roll the six BMC consumers without replacing hosts or
DPU-agent VMs:

```sh
vm --state-dir .state image build -t library/bmc library/bmc
vm --state-dir .state image build -t nico-local/bmc examples/nico-local/bmc
VM_BIN=vm ./examples/nico-local/refresh-bmcs.sh
```

The refresh helper preserves the saved host and DPU definitions, recreates
only the six BMC VMs, and confirms that the persistent per-user `vm daemon`
owns the power listener. It does not restart an already-ready daemon. Each
request is resolved against the BMC's current saved vsock CID and durable UUID
binding, so no controller restart or startup-only name map is required. The
BMC stack entries also carry the deployment hardware profile and DPU count as
guest environment, causing the config drive to run the deployment first-boot
hook before `bmc-mock` is enabled.

After changing the Go DPU hardware boundary or its service integration, update
already-enrolled current-generation DPU VMs without replacing their disks or
NICo-issued identities:

```sh
VM_BIN=vm ./examples/nico-local/refresh-dpu-shim.sh
```

Pass DPU numbers to target a subset, for example
`refresh-dpu-shim.sh 2 3`. The helper builds the separate in-tree NVUE and
flint components, streams only those shims and the current agent/DHCP systemd
units through `vm shell`, installs them atomically, and restarts the hardware
shim and real DPU agent. Images missing the current one-shot ARM64 Scout path
must be recreated so discovery completes before agent enrollment. The VM must
already have the
example's `Nvidia` manufacturer and `BlueField-3 DPU` product in SMBIOS;
changing either immutable machine field also requires recreating the DPU VM.

The exported bridges are `nico-vm-admin`, `nico-vm-fabric`, and
`nico-vm-host-1` through `nico-vm-host-3`. Bridge CNI is used for the two NICo
attachments because a `host-device` NAD would consume an exported veth for one
pod instead of sharing the L2 with several NICo pods. The three private
host-link bridges are not attached to Multus.

## Provision the three systems into NICo

NICo onboarding remains the real supported flow:

1. Authenticate as a provider administrator and select the registered site.
2. Store the site BMC rotation credential and host/DPU UEFI credentials.
3. Register one Expected Machine per host BMC, with its chassis serial and
   fallback DPU serial.
4. Let BMC DHCP and Site Explorer create the host predictions. The generated
   `bmc-mock` profile supplies the host PXE MAC; the host's Go discovery command obtains
   its NICo lease and promotes the prediction through Core.
5. Recreate blank DPU targets and their disposable DPU BMCs once so AAVMF
   obtains the now-authorized admin lease and enters the PXE flow with a fresh
   disk, one-shot boot state, and a current durable power binding.
6. Wait for the flashed image to enroll and start its real `dpu-agent`.

Step 2 is a cluster-operator prerequisite and deliberately does not go through
NICo REST. Stock Core authorizes `CreateCredential` only for its admin CLI
identity; the REST Site Manager identity is not allowed to write Core
credentials. Using the admin mTLS identity and `nico-admin-cli` shipped with
the deployed NICo image, seed the local-lab values once:

```sh
nico-admin-cli -a <core-api-url> credential add-bmc \
  --kind=site-wide-root --username=root --password=nico-local-rotated
nico-admin-cli -a <core-api-url> credential add-uefi \
  --kind=host --password=nico-local-uefi
nico-admin-cli -a <core-api-url> credential add-uefi \
  --kind=dpu --password=nico-local-uefi
nico-admin-cli -a <core-api-url> credential add-host-factory-default \
  --vendor=dell --username=root --password=factory_password
nico-admin-cli -a <core-api-url> credential add-dpu-factory-default \
  --model=bf3 --username=root --password=0penBmc
```

These are disposable lab values, not production defaults. A NICo installation
may already seed them during deployment; the UEFI defaults are create-once, so
do not repeat those commands when non-empty values already exist. This uses
only stock NICo operator interfaces and requires no infra-controller source or
RBAC changes.

`provision.sh` automates only step 3. It never reads a Kubernetes Secret and
uses REST only for site lookup and Expected Machine registration. Put a
provider bearer token in a mode-0600 temporary file using the local Keycloak
flow, then port-forward NICo REST:

```sh
chmod 600 /tmp/nico-provider-token
/snap/microk8s/current/kubectl --kubeconfig "$HOME/.kube/config" \
  -n nico-rest port-forward service/nico-rest-api 18388:8388
```

In another terminal:

```sh
NICO_REST_TOKEN_FILE=/tmp/nico-provider-token \
  ./examples/nico-local/provision.sh

VM_BIN=vm \
  ./examples/nico-local/pxe-boot-dpus.sh

VM_BIN=vm \
  ./examples/nico-local/verify-agents.sh
```

Use `NICO_REST_TOKEN_FILE=-` to pipe a bearer token through standard input
without writing it to disk. `provision.sh` is idempotent by BMC MAC. It
registers:

| System | Host BMC MAC | Chassis serial | Fallback DPU serial |
|---:|---|---|---|
| 1 | `02:00:00:01:00:04` | `020000010004` | `MT020000010003` |
| 2 | `02:00:00:02:00:04` | `020000020004` | `MT020000020003` |
| 3 | `02:00:00:03:00:04` | `020000030004` | `MT020000030003` |

`pxe-boot-dpus.sh` waits 90 seconds by default for BMC discovery and skips any
aarch64 DPU that already finished installation. It treats a retained VM from
the old x86_64 example as a stale target and recreates it. For only the
remaining blank or stale targets,
it uses a scoped stack teardown and the full definitions for each target and
its paired DPU BMC to recreate fresh disks, restore Redfish power authorization,
and re-arm AAVMF's one-shot network boot. All hosts, host BMCs, networks, and
already-installed DPUs remain intact. Set
`NICO_LOCAL_DISCOVERY_WAIT_SECONDS=0` when the inventory already exists.
Set `NICO_LOCAL_DPU_NUMBERS=1` for a single-DPU ARM smoke test; the value may
contain any space-separated subset of `1 2 3`.
`verify-agents.sh` waits up to 20 minutes and requires all three guests to have
an admin lease, an active Go hardware shim, an active real agent, and a machine
ID from the NICo-issued certificate.

Host discovery can be checked independently:

```sh
vm --state-dir .state exec nico-local-host-1 -- \
  systemctl status nico-host-discovery.service --no-pager
vm --state-dir .state exec nico-local-host-1 -- \
  test -f /run/nico-host-discovery-ready
```

After changing either Go host command, rebuild the standalone product and the
`nico-local/node` and `nico-local/bmc` images. Then refresh only their consumers
without disturbing the real DPU-agent VMs:

```sh
VM_BIN=vm ./examples/nico-local/refresh-host-discovery.sh
```

The BMC image is shared, so this deliberately recreates all six BMC VMs as
well as the three hosts. It preserves the three DPU VMs, all five networks,
exports, and private dataplane links.

## Validate real Redfish power control

NICo continues to address the ordinary HTTPS Redfish endpoint on each BMC VM.
The pinned `bmc-mock` authenticates and validates the reset, then invokes the
library-owned virsh shim. The shim sends only the allowlisted action over
vsock. `vm daemon` derives the paired target from the calling BMC VM's CID and
durable `power_target` relationship; the guest never selects a target. A
broker or lifecycle failure is returned to NICo as an error, and Redfish
`PowerState` comes from actual VM state.

The Admin UI can issue the operation from an explored endpoint's **Power
Control** form. For a deterministic command-line proof, capture the host boot
ID, send an authenticated `ForceRestart` through the same BMC Redfish endpoint,
and require a different boot ID afterward:

```sh
VM_BIN=vm ./examples/nico-local/verify-power-control.sh 1
```

The disposable lab BMC defaults are `root` and `nico-local-rotated`; override
them with `NICO_LOCAL_BMC_USERNAME` and `NICO_LOCAL_BMC_PASSWORD`. This path
also exercises the host's normal post-boot `RebootCompleted` report to NICo.

Useful observation commands are:

```sh
nicocli expected-machine list
nicocli machine list
/snap/microk8s/current/kubectl --kubeconfig "$HOME/.kube/config" \
  logs -n nico-system deployment/nico-api -f | grep -iE 'explor|bmc|machine|dpu'
vm --state-dir .state logs nico-local-dpu-1
```

## Create an isolated two-host VPC

Once all three real DPU agents are enrolled, `configure-vpc.sh` creates an
idempotent REST API topology named `nico-local-two-hosts`. It initializes the
local service-account provider and tenant, creates a provider-owned
`10.123.0.8/29` Site IP block and a full-grant tenant network Allocation,
creates an FNN VPC and `/29` VPC prefix, allocates hosts 1 and 2 onto that
prefix, ensures host 3 has no instance allocation, and power-cycles hosts 1 and
2 so their Go host boundaries can acknowledge NICo's requested reboot. The
helper resolves only this example's hosts through NICo's Expected Machine
records, matching both their
names and immutable Redfish chassis serials `020000010004` through
`020000030004`, and follows each record's authoritative `machineId`. That field
is populated only after the Go host discovery boundary has promoted the
Site Explorer prediction; the helper refuses to allocate predicted IDs.

This deliberately releases any older allocation on these three lab hosts when
it points at another VPC or prefix. It does not delete the older VPC or network
resources. Run it only against the disposable `nico-local-host-1` through
`nico-local-host-3` machines created by this example.

The helper calls the live NICo REST API at
`http://127.0.0.1:30388/v2/org/ncx/nico` by default. It does not obtain, print,
or persist credentials, and it supplies the bearer header to `curl` through
standard input instead of a process argument. Pipe a token carrying
`TENANT_ADMIN` and `PROVIDER_ADMIN` through standard input:

```sh
NICO_REST_TOKEN_FILE=- \
  ./examples/nico-local/configure-vpc.sh

VM_BIN=vm \
  ./examples/nico-local/verify-vpc.sh
```

Set `NICO_LOCAL_REST_API` if the REST service is exposed at another address.
Set `NICO_LOCAL_VPC_REBOOT_HOSTS=false` only when an external mechanism will
perform the two required host power cycles. The default reboots only host VMs 1
and 2 after the desired allocations are in place.
`NICO_LOCAL_VPC_PREFIX_LENGTH` defaults to `29`, and
`NICO_LOCAL_SITE_IP_PREFIX` defaults to `10.123.0.8`. Together they describe
the bounded provider block used by this disposable example; the default range
contains all three static host-link addresses. The helper creates or reuses
`nico-local-site-network` and `nico-local-network-allocation`, refusing to use
same-name resources whose network definition has drifted. Override their names
with `NICO_LOCAL_SITE_IP_BLOCK_NAME` and `NICO_LOCAL_ALLOCATION_NAME`.

Each instance supplies a minimal `#!ipxe`/`exit` custom boot definition. The
allocated prefix does not configure the guest: the BMCs are simulators and the
already-running host VMs retain their static `10.123.0.11` through
`10.123.0.13` addresses on `host0`. The real DPU agents receive the resulting
NICo FNN revisions and the Go shim translates the host VRF's EVPN VNI into OVS
VXLAN ports. Host-facing frames remain untagged. If NICo withdraws an Instance,
the real agent replaces its tenant revision with NICo's admin-network revision.
The shim projects that revision onto a different VNI (or removes its OVS bridge
when the revision contains no host dataplane), without independently polling or
interpreting Core assignment state.

`verify-vpc.sh` waits for hosts 1 and 2 to report the same VNI and for host 3
to report either no dataplane or a different VNI. It then proves both sides of
the policy: host 1 can ping host 2, while host 1 cannot ping host 3 and host 3
cannot ping host 1. It also rejects any host-side VLAN action in the OVS flows.

The local cluster's NICo database Adminer is exposed at
[http://127.0.0.1:30081/](http://127.0.0.1:30081/). Select PostgreSQL, use
server `nico-pg-cluster.postgres.svc.cluster.local`, and database
`nico_system_nico` to inspect the live VPC, Instance, and machine records with
your local development database credentials.

If discovery reports missing factory credentials, the NICo installation must
seed the Generic AMI host factory credential (`root`/`factory_password`) and
the DPU factory credential (`root`/`0penBmc`) in its normal Vault paths. Those
are NICo installation prerequisites, not credentials this VM example injects.

## Cleanup

Cleanup removes any legacy transient power-controller unit, the PXE artifact
init container, restores NICo's ordinary pod attachments, removes the NADs and
all five host bridges, withdraws the five exports, and destroys the 12 VMs.
The shared `vm-daemon.service` remains available for other state directories:

```sh
VM_BIN=vm ./examples/nico-local/down.sh
```

Multus and Expected Machines remain because they are cluster-level state. The
top-level PXE override and disabled initial-upgrade policy also remain in the
site ConfigMap so a later lab run is deterministic; remove them manually if
this local NICo installation is repurposed.
