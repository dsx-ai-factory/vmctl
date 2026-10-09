<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo, DPU, and BMC local acceptance lab

This example builds and runs a self-contained NICo development lab with one
control-plane VM and three modeled systems. Each system contains an
architecture-native host, an arm64 DPU, a host BMC, and a DPU BMC, for 13 VMs
in total. The tenant hosts are aarch64 on arm64 lab hosts and x86_64 on amd64
lab hosts. Private host/DPU links prevent a host from bypassing its paired DPU.
One runtime stack file, [`vm.yaml`](vm.yaml), declares the control plane and all
twelve target machines.

The example is an end-to-end behavioral test of NICo orchestration, DPU
discovery and enrollment, Redfish power control, and control-plane restart
portability. It is not a claim that generic QEMU reproduces BlueField firmware,
PCIe, DMA, offload performance, or physical hardware sanitization.

## Self-contained build

The host supplies the repository-built `vm` CLI and its ordinary hypervisor
dependencies. It does not supply a NICo checkout, Helm, kubectl, Docker,
MicroK8s, a container registry, or prebuilt NICo payloads.

The expensive work belongs to the grouped NICo image chain under
`library/nico/`:

1. `deps/` and `deps-arm64/` build `library/nico-deps-amd64` or
   `library/nico-deps-arm64` and initialize MicroK8s, its embedded registry,
   and the guest-local build and deployment tooling.
2. `images/` and `images-arm64/` build the matching
   `library/nico-images-<architecture>` image, fetch the selected NICo tag or
   commit inside its build VM, and build native Core and REST images plus the ARM64
   `forge-scout`, `forge-dpu-agent`, and `forge-dhcp-server` payloads. It pushes
   those payloads to the MicroK8s registry retained in the image and records the
   requested version and resolved source commit. The controller and Scout default is pinned separately in
   `library/nico/source.env`; the BMC mock can be upgraded independently.
3. `control-plane/` and `control-plane-arm64/` build
   `library/nico-amd64` or `library/nico-arm64` and deploy those retained
   images at build time with one Vault instance and one PostgreSQL instance.
4. `lab/` builds the local `nico-local/control-plane` tag. This is the first
   layer containing example-owned control-plane payloads: the patched
   `bmc-mock` image, lab integration, and architecture-selected static PXE
   tooling. An arm64 build contains only ARM64 boot artifacts; an amd64 build
   also retains NICo's x86_64 Scout bundle for its x86_64 tenant hosts. It does
   not contain the site-specific DPU disk or its CA, and it does not clone,
   build, or deploy upstream NICo.

The first three images are catalog-owned reusable artifacts. On `main`, the
library acceptance workflow resolves or publishes each one under its immutable
`inputs-<input-hash>` tag and runs its focused acceptance test. The `lab/` recipe
is deliberately outside a literal `build/` directory, so catalog discovery
does not publish it; this example builds it explicitly from the native
`library/nico-<architecture>` image.

Including the Ubuntu root, each `library/nico-<architecture>` has four qcow layers and
`nico-local/control-plane` has five. OCI registry chunking is separate from
that qcow backing chain and may create a different number of blobs.

After the control-plane VM starts, `vm image export --flatten` streams the DPU
image directly into a guest publisher. The publisher adds the DPU disk to the
already-built static PXE artifact in the embedded registry; no host temporary
VMI or second control-plane image build is involved. All mkosi, Docker,
package, source, and container work remains inside a guest image build.

## Runtime portability

During construction the final library layers record certificate
fingerprints and transient build addresses. On the first runtime boot it
uses the example's cloud-init environment to create its final internal bridges,
refreshes the staged MicroK8s certificates once, and verifies that neither
build-time nor runtime IP addresses leaked into the serving certificate.
Ordinary restarts reuse that refreshed identity.

MicroK8s restarts the deployed pods after a VM start. The image-owned Vault is
unsealed after MicroK8s recovers; NICo and the DPU agents must then recover
without redeployment from the host.

## Production components and modeled hardware

The lab runs NVIDIA's public `bmc-mock`, the architecture-native host boot
artifacts, and ARM64 `forge-scout`, `forge-dpu-agent`, and
`forge-dhcp-server` components. NICo remains
authoritative for discovery, machine identity, lifecycle, allocation, and VNI
selection. The example uses public NICo APIs and does not write its database
directly.

`bmc-mock` is built from the exact public `infra-controller` commit pinned by
[`library/bmc/bmc-mock`](../../library/bmc/bmc-mock). Upstream provides configurable
DPU firmware fields. Downstream patches adapt Redfish boot order, one-time boot,
virtual media, and HPE resets to the bounded VM adapter. In
this lab that adapter can act only on the stack-declared power target and maps
network-first order to the daemon's pending one-shot network boot. This is
enough for NICo's discovery transition without giving a guest persistent or
arbitrary VM control. The BMC image defaults model BlueField BMC, UEFI, CEC,
and NIC firmware versions and can be overridden through the corresponding
Packer variables.

Generic QEMU does not emulate BlueField PFs, VFs, representors, firmware VPD,
HBN, or an accelerated dataplane. The reusable
[`library/dpu`](../../library/dpu) image supplies two explicit compatibility
boundaries:

- `nico-hardware-shim` implements the authenticated NVUE calls used by the real
  DPU agent and projects NICo-selected VNI intent onto Open vSwitch; and
- `nico-flint`, installed as `flint`, supplies the minimum BlueField-3 firmware
  VPD unavailable from generic QEMU.

Each host PXE-boots NICo's architecture-matched Scout bundle for inventory.
On arm64, the first-stage firmware bootstrap is NICo's source-built ARM iPXE;
NICo's normal `/pxe` response then supplies the machine identity and controller
addresses to the source-built Scout loader and root filesystem. Blank DPUs boot
the distinct ARM64 qcow imager before running official Scout from their installed
disk and starting the production agent.
Scout must complete controller-selected discovery, after which the DPU agent
enrolls with a Core-issued certificate. Generic QEMU intentionally reports the
hardware it actually exposes; the example does not synthesize production GPU,
TPM, disk, or PCIe inventory.

The host image is a small example-owned child of the native
`library/ubuntu-26.04-amd64` or `library/ubuntu-26.04-arm64` root.
It assigns 8 GiB of memory because Scout downloads its roughly 1.5 GiB root
filesystem into `/run`, whose default tmpfs limit is 20 percent of guest RAM,
before mounting it for discovery.
Its first-boot script configures the fixed admin fallback and private host-link
addresses used by the VPC dataplane test. Host discovery runs from NICo's
ephemeral PXE image, so the installed host image contains no external lifecycle
adapter or synthetic host-discovery service. The installed OS does not create
or modify UEFI boot entries. NICo selects network-first boot through Redfish,
and the bounded BMC adapter arms the daemon's durable one-shot network boot for
the next hard power cycle.

The daemon's indexed one-shot network boot enters the firmware's PXE entry.
The example relay recognizes only the three declared host admin MACs and
supplies the architecture-matched iPXE bootstrap over TFTP, which returns the
host to NICo's normal HTTP Scout boot flow. The following reboot returns to the
installed disk. No option ROM or NICo payload is embedded in the host image,
and the flow does not depend on writable OVMF or AAVMF variables.

OVMF and AAVMF native HTTP clients may omit DHCP vendor-class or architecture
options, although NICo uses both to choose its HTTP-boot response. The
example-local DHCP relay supplies the host-architecture-matched UEFI HTTP
identity only for the three known host admin MACs when a request has the
firmware root-path shape, has no hostname, and has no identity of its own. A
later installed-OS discovery clears the cached firmware identity, so this
compatibility rule cannot leak into ordinary host DHCP.

> **TODO:** Remove `nico-local-dhcp-relay`. It is an example-only compatibility
> shim for the current NICo/QEMU lab behavior, not an intended NICo deployment
> component. Keep the workaround isolated here until the modeled clients can
> use NICo's DHCP, boot, and registry paths directly; do not promote it into
> reusable library behavior or production guidance.

The repository-built `vm daemon` owns local QEMU lifecycle. Each BMC may act
only on its stack-declared `power_target`; the daemon derives that target from
the calling guest's kernel-reported vsock CID. A BMC never receives a state
path, QMP socket, arbitrary machine selector, or general daemon API.

## Networks

The control-plane VM connects directly to the same managed `vm` networks as
the other guests. Multus gives selected NICo pods secondary interfaces on the
guest-local `nico-vm-admin` and `nico-vm-fabric` bridges. DHCP, PXE, BMC, API,
and fabric traffic therefore reaches the modeled systems at L2; no host network
export is required. The PXE pod serves its normal API and artifacts on port
8080 and a second copy of the same source-built service on port 80 for the
iPXE compatibility path. ARM64 labs do not build or publish the x86_64 bundle.

| Plane | CIDR | Reserved addresses |
|---|---|---|
| Admin | `192.168.49.0/24` | relay `.1`, DHCP/internal MetalLB `.200`-`.220`, external MetalLB `.221`-`.230`, PXE TFTP `.231`, control-plane registry `.250` |
| BMC underlay | `192.168.50.0/24` | relay `.1`, API `.176`, DHCP `.200`, proxy `.210` |
| Fabric | `10.120.0.0/24` | DPUs `.21`-`.23`, API `.176` |
| Site tenant-fabric pool | `10.123.0.0/24` | NICo allocates the example tenant a `/29` from this pool |
| NICo-local VPC prefix | `10.123.0.0/29` | host endpoints `.3`, `.4`, and `.5` |

Installed DPUs and BMCs use the relay's `192.168.50.1:32000` TCP endpoint,
which forwards to the control-plane registry at `192.168.49.250:32000`
without routing the two lab subnets on the host. NICo PXE serves the
behavioral disk chain and ARM64 qcow-imager from direct Multus addresses.

This is the example's default address plan, not an image-level contract. The
stack passes the complete topology through cloud-init. On first boot the
control plane renders NICo's site values, updates the MetalLB pools, and
prepares the Multus attachments while the affected stateless deployments are
stopped. It starts API and REST once, after topology and certificate setup;
PXE, DHCP, BMC proxy, and the relay remain stopped until enrollment. The same
runtime values drive Multus, DHCP relay, DNS, PXE, and registry endpoints.
The DPU, BMC, host, and ARM disk-imager images also require their addresses and
origins from that runtime environment. To relocate the lab, update the values
in `nico-bootstrap.vm.yaml` and `vm.yaml` together; the image build does not
need topology-specific edits.

## Preparation and enrollment

The workflow has an explicit boundary between creating the lab and allowing
NICo to discover it. This prevents Site Explorer from finding a machine before
its Expected Machine record exists.

```sh
./examples/nico-local/prepare.sh
```

Preparation builds the images, starts the complete stack, waits for the
control plane, and uses the host-published REST API to register all three
Expected Machines. The target VMs are running at this point, but NICo's
discovery-facing services are still stopped.

```sh
./examples/nico-local/enroll.sh
```

Enrollment publishes the DPU image, seeds the disposable credentials, and
starts one replica each of the already-configured discovery services. Startup
uses scale-to-zero plus hard deletion for stateless pod replacement instead of
rolling updates; Vault and PostgreSQL are never included in that path. The
original full workflow remains available through `run.sh`, which performs both
phases in order.

The stack publishes these loopback-only host endpoints:

| Host endpoint | Service |
|---|---|
| `https://nico-api.nico-local.test:18443/admin/` | NICo Core administration UI |
| `http://127.0.0.1:18388/` | NICo REST API |
| `http://127.0.0.1:18082/` | Keycloak |
| `http://127.0.0.1:18088/` | Temporal UI |

The Core certificate is issued for `nico-api.nico-local.test`. Resolve that
name to `127.0.0.1` locally when opening the Core UI.

## Security boundary

This is a disposable debug lab, not a production control plane. The captured
control-plane image retains initialized single-node Vault state and the
Kubernetes secret used to unseal it after a restart. The lab layer also installs
known BMC, UEFI, factory, and Keycloak client credentials. Do not expose the
guest networks or publish the example-only `nico-local/control-plane` artifact to an
untrusted registry. A dedicated user may replace Vault or rotate all lab
credentials in a derived image, but that is outside this example's acceptance
contract.

## Run the acceptance test

Install the host dependencies and build `vm` first:

```sh
sudo vm host deps --install --build-tools
just build
```

Then run the complete workflow:

```sh
./examples/nico-local/test.sh
```

The optional argument selects a NICo release tag or full lowercase commit SHA.
It defaults to the revision validated by this example,
`cefabca687c50384d52161eea744349b947fb7ba`. To select a release tag instead:

```sh
./examples/nico-local/test.sh v2.0.2
```

`NICO_VERSION=v2.0.2 ./examples/nico-local/test.sh` is equivalent. A positional
argument takes precedence over the environment variable. The separately
patched `bmc-mock` remains on its integrity-checked source pin, so a different
NICo version must remain compatible with that mock and the modeled firmware
policy. An explicit version is rejected with `NICO_LOCAL_REUSE_IMAGES=true`
because reuse would bypass the requested source build.

Usable KVM is required for the default source-building workflow. The example
selects amd64 control-plane, BMC, and host images on an x86_64 machine and
arm64 variants on an aarch64 machine; build those images on the target host
rather than cross-emulating the control plane. The first run
is intentionally substantial because it builds the Ubuntu roots, reusable
NICo/BMC/DPU layers, a bootstrap control plane, the behavioral DPU image, and
then the final control-plane image with its PXE artifact already installed.

Running already-built images is separate: the runtime uses KVM when available
and falls back to QEMU software emulation when it is not. Tenant hosts, BMCs,
and the control plane use the lab host's native architecture; ARM64 DPUs use
TCG on an x86_64 host. Set
`NICO_LOCAL_REUSE_IMAGES=true` only when the complete image set is already
present in the selected state directory.

The acceptance path verifies:

- all 13 VMs and their guest-local network attachments;
- the native host Scout bundle, ARM PXE artifact, and complete exported qcow layer chain;
- official Scout completion on every host and DPU, plus DPU-agent enrollment;
- the pinned BMC, UEFI, CEC, and NIC firmware inventory from both BMC views;
- a two-host FNN VPC, NICo-selected shared VNI, and isolation from host 3;
- DPU restart through its real `bmc-mock` Redfish endpoint;
- MicroK8s and NICo recovery after a control-plane stop/start;
- stable certificates across ordinary restart with no build-time or runtime IP
  SAN leakage; and
- DPU-agent recovery after the control-plane restart.

VPC API calls execute inside the control-plane VM against its ClusterIP. The
REST and UI publications are loopback listeners; the host still does not export
or route the lab networks.

Successful tests tear down the disposable lab. Set `NICO_LOCAL_KEEP=true` to
retain it. Set `NICO_LOCAL_REUSE_IMAGES=true` while diagnosing an already-built
lab; the normal acceptance run rebuilds the images so stale tags cannot hide
changes.

Manual teardown is:

```sh
./examples/nico-local/down.sh
```
