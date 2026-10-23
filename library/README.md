<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Reusable lab image library

Every publishable image owns a literal `build/` directory containing one
`Image.pkr.hcl`. The recipe declares its full logical name in `local.vm_name`
and its optional single parent in `local.vm_from`. An image that consumes files
outside its owning directory declares those library-relative paths in
`local.vm_input_paths`. An image that consumes repository source outside
`library/` declares normalized repository-relative paths in
`local.vm_repository_input_paths`. The standalone builder under
`tools/builder/` discovers those directories, validates the resulting parent
graph, calculates image input hashes, and assigns CI layers 0 through 6.
[`catalog.yaml`](catalog.yaml) retains
acceptance-test ownership and current workflow metadata; it does not define
image composition. The [durable library build contract](../docs/reusable-library.md)
defines discovery, dependency depth, names, and publication.

The Ubuntu root recipes follow the release image and its adjacent upstream
`SHA256SUMS` manifest together. Published roots are consumed by OCI manifest
digest; capability and L0 acceptance builds therefore receive a local parent
URL and checksum calculated by `vm`, rather than following a registry tag.

## Manual publication

Builds are only hermetic if you only reference files within your build directory.
Core hashes the selected build directory; planner metadata for other paths does
not extend that cache key. Stage every consumed source, script, configuration,
and imported artifact inside `build/` before invoking `vm image build`. Compile
image-owned binaries inside the recipe after cache lookup. Explicit managed
parents remain dependencies and must be built or pulled first.

The library build planner and core image builder share one deterministic input
hash implementation. The planner hashes the content, repository-relative path, and executable
mode of regular files in the image's owning directory, excluding `tests/` and
generated `output/` trees. It also hashes each explicitly declared
`local.vm_input_paths` and `local.vm_repository_input_paths` tree and the
calculated planner hash of the image's parent. The core builder's persisted
cache metadata instead records the resolved parent's immutable output image
hash, so rebuilding a changed parent invalidates a later child build.
The planner reports changes for that image and its descendants. Core cache
invalidation depends on staging consumed inputs inside the selected build
directory and on the resolved parent's output hash. DHCP, NAT, and PXE keep
their runtime payloads inside each image's build directory.

The Ubuntu roots and core network and development images publish
architecture-suffixed amd64 and arm64 variants. DHCP, NAT, and PXE share the
same runtime configuration contract across both architectures. The NICo graph
publishes amd64 and arm64 variants of
`library/nico-deps-<architecture>:latest`,
`library/nico-images-<architecture>:latest`, and explicit control-plane
contracts. `library/nico-dpf-amd64` and `library/nico-dpf-arm64` are the
architecture-native DPF-backed control planes;
`library/nico-pxe-amd64` and `library/nico-pxe-arm64` are their `--skip-dpf`
siblings. Consumers therefore select both an
architecture and an immutable provisioning contract rather than a build flag.
`library/nico-lab-amd64:latest` and `library/nico-lab-arm64:latest` are catalog
images built from `library/nico/lab/build` and `library/nico/lab-arm64/build`.
They extend the matching DPF control plane with lab artifacts. The manual
GitHub workflow's choice list currently does not offer these two images.

Planner, workflow, acceptance catalog, and general `vm` source changes are not
image inputs by themselves. When shared builder semantics materially change
the produced image, the shared build-input schema must be bumped so every
artifact is intentionally invalidated. Test directories instead feed a
separate test fingerprint together with the shared library-test harness and
every image the test consumes.

The planner prints the complete per-image input set and composite hash for
build logs and local diagnosis:

```sh
build/bin/library-builder --library-dir library inputs library/dhcp-amd64
build/bin/library-builder --library-dir library node library/dhcp-amd64 input-hash
```

NVCR uses one flat repository per image beneath the configured organization or
team. Nested logical names replace `/` with `--` in that repository segment;
flat names retain their existing spelling. Publication uses the mutable
`latest` tag deliberately. The GitHub workflow has only a manual dispatch
trigger, accepts one catalog image, and builds and publishes only that image.
It never expands the request into a matrix or recursively publishes parents.

Build in parent-first order. A child build pulls its parent's `latest` image
from NVCR, so that parent must already exist. Every library build requires a
host with usable KVM. The manual workflow stops before building on a TCG-only
builder. Automatic library publication must not be restored until its builder
nodes provide KVM.

To build and publish one image locally or through equivalent runner setup:

```sh
NVCR_REPOSITORY=nvcr.io/<organization>/<team> \
VM_INTEGRATION_LIBRARY_TAG=latest \
just library-publish dhcp-amd64 build-push
```

Build catalog images explicitly in parent-first order:

```sh
just library-list
just library-build ubuntu-26.04-amd64
just library-build vmctl-dev-amd64
just library-build dhcp-amd64
just library-build nat-amd64
just library-build pxe-amd64
# On an ARM64 KVM host, select the matching arm64 variants.
just library-build ubuntu-26.04-arm64
just library-build vmctl-dev-arm64
just library-build dhcp-arm64
just library-build nat-arm64
just library-build pxe-arm64
```

Run these commands on the prepared VM test host. Image builds never recursively
build or pull a missing parent; every image runs its checked-in recipe, and
`vm` resolves the recipe's `local.vm_from` from the selected image catalog.

Stacks consume the resulting library tags without attaching repository paths:

```yaml
version: "0.2"
name: lab
vms:
  gateway:
    image: library/nat-amd64:latest
    env:
      NAT_CIDR: {value: 10.77.0.0/24}
    allow_egress: true
```

The capability images consume these VM environment values on first boot and
reapply them on later boots. NICo control planes also retain the topology used
during image construction, as described below:

| Image | Required VM environment | Purpose |
| --- | --- | --- |
| `library/bmc-amd64`, `library/bmc-arm64` | Redfish after binding a runtime power target | Include the pinned architecture-native `bmc-mock` application, startup service, and compiled virsh-to-vmd power shim; no runtime registry pull. |
| `library/dhcp-amd64`, `library/dhcp-arm64` | `DHCP_CIDR` | Configures a static service interface, serves offsets 10 through broadcast-minus-2, and forwards DNS through the configured upstream resolver. |
| `library/dpu` | None | Supplies the ARM64 NICo DPU guest layer: workload prerequisites, agent launcher units, writable HBN layout, and the compiled NVUE/flint QEMU shims. |
| `library/nat-amd64`, `library/nat-arm64` | `NAT_CIDR` | Configures a static internal interface, exposes a forwarding resolver on that address, and masquerades through the DHCP-configured uplink. |
| `library/tor-amd64`, `library/tor-arm64` | None until configured by a derived deployment | Preinstall stock FRR and generic IPv4/IPv6 forwarding; a site child owns BGP policy and fabric interfaces. |
| `library/nico-deps-amd64`, `library/nico-deps-arm64` | None; build-stage image | Install and initialize native MicroK8s, its registry and required addons, and the NICo build/runtime toolchain. |
| `library/nico-images-amd64`, `library/nico-images-arm64` | None; build-stage image | Clone NICo and build native upstream Core, REST, DNS, Keycloak, and DPF service payloads and charts plus the ARM64 DPU payloads. The AMD64 variant also builds the x86 PXE bundle. |
| `library/nico-dpf-amd64`, `library/nico-dpf-arm64` | `NICO_ADMIN_MAC`, `NICO_FABRIC_MAC`, `NICO_ADMIN_ADDRESS` | Deploy complete architecture-native DPF-backed single-node NICo stacks from the matching `library/nico-images-*` parent. The current supported address is `192.168.49.250/24`; `NICO_NETWORK_MTU` defaults to 1500, which is also the current deployed topology's supported MTU. |
| `library/nico-pxe-amd64`, `library/nico-pxe-arm64` | Same as `library/nico-dpf-*` | Deploy architecture-native single-node NICo stacks with `--skip-dpf` for PXE-managed DPU provisioning. |
| `library/nico-lab-amd64`, `library/nico-lab-arm64` | Same as its selected NICo parent | Adds the patched BMC mock, static PXE tooling and boot artifacts, and NICo-local integration on top of a fixed control-plane image. The running PXE example streams its site-specific DPU payload into this VM, so that payload and its CA are not captured in the control-plane image. It is built explicitly by the examples and is not offered by the manual publication workflow. |
| `library/pxe-amd64`, `library/pxe-arm64` | `PXE_CIDR` | Configures a static service interface and renders matching iPXE/autoinstall URLs. |
| `library/vmctl-dev-amd64`, `library/vmctl-dev-arm64` | None | Provides the current `vm` build on a doctor-verified, nested-KVM-ready 220 GiB host with Go, `just`, and `ripgrep`. |

The network images render their checked-in `netplan.yaml.tmpl` during the
cloud-init configuration hook. Defaults retain the catalog convention while
each address remains independently configurable:

| Image | Optional address overrides | Default |
| --- | --- | --- |
| `library/nat-amd64`, `library/nat-arm64` | `NAT_ADDRESS` | CIDR offset 1 with the CIDR prefix |
| `library/pxe-amd64`, `library/pxe-arm64` | `PXE_ADDRESS`, `PXE_GATEWAY`, `PXE_DNS_SERVER` | CIDR offsets 2, 1, and 3 respectively |
| `library/dhcp-amd64`, `library/dhcp-arm64` | `DHCP_ADDRESS`, `DHCP_ROUTER`, `DHCP_DNS_SERVER`, `DHCP_UPSTREAM_DNS_SERVER`, `DHCP_BOOT_SERVER` | CIDR offset 3, offset 1, the DHCP address, the router, and offset 2 respectively |

Rendered plans replace the root image's catch-all DHCP configuration. DHCP is
enabled only on the NAT uplink; NAT's internal interface and the PXE and DHCP
service interfaces remain static across lease activity and reboots.

Every library image must consume `VM_SSH_AUTHORIZED_KEY` on first boot and
atomically install it for the `vm` account. The `vm` tool owns this value: before
`vm create`, `vm run`, or `vm stack up` creates a machine, it ensures one
Ed25519 key pair beneath the selected state directory at `ssh/identity` and
`ssh/identity.pub`, then writes the public key to the machine config drive as
`VM_SSH_AUTHORIZED_KEY`. A stack declaration cannot override this
platform-owned value. Later starts, restarts, clones, and `vm shell` reuse the
same state identity, so users do not need to create, select, or pass SSH keys.

`vm image build` uses that same state identity for its Packer communicator and
injects the public key into the image under construction. This keeps personal
image builds immediately manageable while the library first-boot contract
replaces the build-time authorization with the identity belonging to the state
directory that runs the machine. The private key never enters the image,
config drive, or registry.

DHCP and PXE use the first non-loopback NIC as their internal network. NAT
identifies its uplink from the existing IPv4 default route, then uses another
non-loopback NIC as its internal network. If no default route exists, NAT falls
back to the first NIC as internal and the second as uplink. Set
`NAT_INTERNAL_INTERFACE` and `NAT_UPLINK_INTERFACE` to override that detection;
`PXE_INTERFACE` and `DHCP_INTERFACE` override the corresponding single-interface
detection.
Each configurable network image installs one shared oneshot dispatcher. On
later boots it reapplies the runtime environment, renders and applies its
netplan, restarts the relevant service, and emits one fresh readiness marker.

Library build hosts must expose usable KVM. Build and run the core arm64
variants on an ARM64 KVM host and amd64 variants on an x86_64 KVM host. The
DHCP, NAT, PXE, and vmctl-dev variants each inherit their matching Ubuntu 26.04
root. BMC and NICo also publish both architectures. Catalogs remain host-local;
use image export/import or the registry workflow when another host needs an
image. `library/dpu` inherits from `library/ubuntu-24.04-arm64` to match
BlueField's Ubuntu userspace for native HBN.
The DPU image adds Ubuntu's HWE kernel for software RDMA and the `fwctl`
interface required by native DOCA telemetry, and loads `fwctl` on boot.

The NICo recipes are grouped under `library/nico/`. Each published
control-plane chain has four qcow layers: the Ubuntu root followed by the
`deps/` and `images/` derivations, then either `control-plane/` for DPF or
`pxe/` for PXE. The `lab/` and `lab-arm64/` derivations add a fifth qcow layer.
OCI transport chunking is independent of these qcow backing layers and may
produce a different number of OCI blobs.

`deps/` and `deps-arm64/` produce the architecture-suffixed
`library/nico-deps-*` images and initialize MicroK8s and the build toolchain.
Its `microk8s_channel` image-build variable selects the versioned MicroK8s
channel; this is intentionally not a runtime cloud-init setting because the
snap and cluster are created in that layer.
`images/` and `images-arm64/` produce `library/nico-images-*`, fetch one exact upstream commit and
performs the expensive image builds once, stores every required payload in the
embedded registry, and retains the ARM64 Scout binary and pinned source
revision. `control-plane/` and `control-plane-dpf-arm64/` produce the
architecture-native `library/nico-dpf-*` images, apply the single-node
prerequisite configuration, and install the DPF operator, CRDs, and controllers
during image construction. The DPF recipes load their checked-in `topology.env`, enable DPF in the Core
values, and run the upstream prerequisite installer during image construction.
Runtime MAC selection configures guest interfaces; it does not defer the whole
DPF installation until first boot. `pxe/` produces `library/nico-pxe-amd64`, while
`control-plane-arm64/` produces `library/nico-pxe-arm64`; both deploy with
`--skip-dpf`. These reusable derivations contain no behavioral DPU or patched
BMC payload. `lab/` and `lab-arm64/` produce `library/nico-lab-amd64` and
`library/nico-lab-arm64` from their matching DPF parents and add lab artifacts. The PXE example streams its flattened DPU image into the running
control plane, where it is published as the final PXE artifact layer. No
control-plane image therefore captures a site-specific DPU disk or its CA. The
examples do not clone NICo or rebuild its
upstream containers.

The final image assigns 8 vCPUs, 16 GiB of memory, and a sparse 220 GiB disk.
On first runtime boot it reads the admin and fabric MACs, admin address, and
optional MTU from `/etc/vm/environment`, creates the two NICo-facing bridges,
refreshes staged MicroK8s certificates once against the final guest identity,
and waits for the deployed API workloads. Ordinary restarts reuse that
identity and MicroK8s restarts the retained workloads. A derived image may set
`NICO_CONFIGURE_RUNTIME=false` only during its own construction, then restage
the certificate refresh before publication.

The 220 GiB value is virtual capacity, not a transfer-size promise. The
`nico-images` derivation retains a populated container registry and therefore
dominates the allocated and published bytes. Sparse qcow extents and OCI
chunking determine the actual storage and transfer size for a particular
build; inspect the resulting manifest rather than treating virtual disk size
or qcow layer count as OCI blob size or count.

The AMD64 payload build verifies its published x86 boot bundle, then removes
the duplicate source-tree outputs and the PXE Cargo, sccache, and mkosi package
caches before capturing the image. The pinned source, ARM installer profiles,
published boot artifacts, and service registry remain available to child
images. These savings require rebuilding the payload image and its children;
cleaning a running VM cannot shrink its immutable parent layers.

Both payload architectures also remove the intermediate `nico-buildcontainer`
repository after the final image/chart push. The finalizer stops the embedded
registry, runs its existing garbage collector against the same storage in a
temporary Kubernetes job, then removes the job and restores the registry.
Shared blobs and untagged manifests referenced by image indexes are retained.

Both dependency architectures enable containerd's `discard_unpacked_layers`
setting before workload addon setup. Kubernetes can retain unpacked runtime
snapshots while collecting compressed cache layers. The direct NICo Core
preload also runs guarded collection, since the CRI setting does not apply to
`ctr` pulls. Rebuild from `nico-deps` through the payload, control plane, and
final lab to place the savings in the layers that originally own those bytes.
The disposable AMD64 experiment passed reboot and pod recreation checks;
rebuilt allocation and transfer sizes remain unmeasured.

The examples use this default topology:

| Purpose | Address or range |
| --- | --- |
| Admin network | `192.168.49.0/24` |
| Internal MetalLB pool | `192.168.49.200-192.168.49.220` |
| External MetalLB pool | `192.168.49.221-192.168.49.230` |
| Embedded registry and control-plane bridge | `192.168.49.250:32000` and `192.168.49.250/24` |
| BMC underlay | `192.168.50.0/24` |
| Fabric | `10.120.0.0/24` |

The DPF image starts with the topology used during image construction.
Runtime MAC variables select the NICs backing the admin and fabric bridges;
an optional OOB MAC selects the OOB bridge. `NICO_CONFIGURE_TOPOLOGY` defaults
to false. When explicitly enabled, its runtime hook renders site values and
updates MetalLB and the NICo Helm release; it is not a deferred first-time DPF
installer. Keep runtime configuration consistent with the baked DPF site.

Multus gives selected NICo pods secondary interfaces on the guest-local
`nico-vm-admin` and `nico-vm-fabric` bridges. Those interfaces place DHCP, PXE,
BMC, API, and fabric traffic directly on the same guest-visible L2 networks as
the modeled systems; no host-side network export is part of this topology.

`library/nico-dpf-*`, `library/nico-pxe-*`, and the example control-plane
images are debug/development images, not
production control planes. They retain initialized single-node Vault state and
its Kubernetes-managed unseal material. The lab also installs known disposable
BMC, UEFI, factory, and Keycloak client credentials. Keep the images and their
networks inside a trusted test environment. A derived deployment can replace
Vault and rotate every credential, but doing so is outside this image's
acceptance contract.

The DPU layer packages the NICo agent launcher units and the independent NVUE
and flint behavioral boundaries under [`library/dpu/shims`](dpu/shims). The
build cross-compiles and installs both shims, while keeping their implementations
and tests separate. It also installs the writable HBN filesystem layout needed
by the production agent containers. These services remain disabled in the
unconfigured library image.

The agent and DHCP executable payloads remain NICo-owned OCI images; the guest
units pull the references supplied by a configured consumer. DPU identity,
site trust, credentials, control-plane addresses, container references,
per-machine topology, and service enablement belong to the derived deployment
image or runtime configuration. The layer makes no readiness claim about
physical BlueField firmware or acceleration.

The [BMC layer](bmc/README.md) packages the built, pinned `bmc-mock` application,
its startup service, and the independent Go shim under
[`library/bmc/shims`](bmc/shims). Its build verifies the public source pin and
applies the readable VM-adapter patches under
[`library/bmc/bmc-mock`](bmc/bmc-mock). A deployment declares `power_target` and
can override the default hardware profile, role, instance index, and firmware
metadata. First boot starts the preloaded application without a registry or
additional image layer. A missing container or target binding fails startup.
The service bind-mounts the
static shim into the pinned `bmc-mock` container as its `--virsh-path`. The
shim calls vm's existing AF_VSOCK protocols directly and supports only the
bounded power, boot-order, and standard read-only `ConfigCd` surfaces required
by the modeled hardware. It does not interpret DPF firmware requests or expose
an arbitrary machine selector, state path, QMP socket, or general daemon API.
Suspend, resume, and NMI are not part of this layer's contract.

On x86_64, the ARM root recipe and `vm` runtime use `cortex-a72` as the default TCG
CPU. QEMU 10's synthetic `max` CPU can leave AAVMF spinning before disk boot;
an explicit CPU selection is still honored. The ARM root gives its SSH
readiness probe 30 seconds per attempt so the same image remains usable when a
native host falls back to slower TCG. Both Ubuntu 26.04 roots rely on the
distribution's runtime-generated `sshd-vsock.socket` instead of carrying a
second socat bridge for guest management.
The Ubuntu 24.04 ARM root supplies `vm-vsock-ssh.service`, a socat bridge to
local SSH, because that release does not generate the vsock socket.

## Image tests

Library tests belong to the image that owns their contract. The catalog maps
each case to its ordinary `vm.yaml`, assertion-focused `test.sh`, and image
dependencies. The shared runner validates and starts the stack, runs assertions, and
always tears the stack down. A case may also provide `prepare.sh` to build a
test-owned fixture and export its Packer input before stack validation and
startup. A `requires-power-daemon` marker asks the runner to provide the
host-wide BMC power listener when the ambient daemon does not already own it.
Those cases send VM commands to that same daemon so a second reconciliation
scheduler cannot hide blocked power operations. Other cases use an isolated
command-only daemon.

For example, a case directory contains:

```text
library/network/pxe/tests/services/
├── vm.yaml
└── test.sh
```

List and run cases from the repository root:

```sh
just test-library-list
just test-library bmc/redfish-power
just test-library nico/deps/toolchain
just test-library nico/images/payloads
just test-library nico/microk8s
just test-library nico/pxe-microk8s
just test-library network/pxe/services
just test-library network/dhcp/arm64/leases
just test-library network/nat/arm64/gateway
just test-library network/pxe/arm64/services
just test-library roots/ubuntu-26.04-arm64/boots
just test-library agents/vmctl/host-ready
```

Tests use images already present in `.state` by default. Select another local
catalog with `VM_LIBRARY_TEST_STATE_DIR`. Set
`VM_LIBRARY_TEST_KEEP_FAILED=1` to retain a failed stack and its runtime logs
for diagnosis; clean up that exact stack through `vm stack down` afterward.
Service-dependent cases run named readiness tasks with a 120-second default
bound. Set `VM_LIBRARY_TEST_SERVICE_TIMEOUT_SECONDS` to a positive number of
seconds when software emulation needs a different bound. A failed readiness
task reports the unit state, status, and recent journal lines. Set
`VM_LIBRARY_TEST_DIAGNOSTICS_DIR` to retain an owner-only failure bundle with
the test output, daemon logs, QEMU logs, and stack status; CI uploads that
bundle for failed library tests before removing per-run state.
Ephemeral sockets default to a short owner-only directory under `/tmp`; set
`VM_LIBRARY_TEST_RUNTIME_PARENT` to another short, absolute, owner-writable
directory when `/tmp` is unsuitable.
To pull a missing `latest` image explicitly from the registry, supply the
registry inputs and opt in:

```sh
NVCR_REPOSITORY=nvcr.io/<organization>/vm-integration \
VM_INTEGRATION_LIBRARY_TAG=latest \
VM_LIBRARY_TEST_PULL=1 \
VM_LIBRARY_TEST_STATE_DIR=.state/library-test-network-stack \
just test-library network-stack
```

Each catalog image retains a focused local acceptance case.
The BMC case derives a fixture image from `library/bmc-amd64`, preloads a local
Redfish contract container, pairs it with an amd64 target, and verifies that an
authenticated `ForceRestart` changes the target guest's boot ID through the
production service runner and packaged virsh shim. That power-adapter fixture remains separate from the real application check.
The ARM64 boot case and `bmc/tests/standalone/run.py` exercise the application
preloaded in the library image directly, including target authorization and
registry-free startup.
The separate `network-stack` composition case proves DHCP, NAT, PXE, DNS, and
HTTP interoperability across standalone images. Run these checks explicitly
with `just test-library`; the manual GitHub publication workflow builds and
pushes one image and does not run the old automated acceptance matrix. The
primary `getting-started` example and the core `simple-pxe` case may consume
the recipes.
