<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Reusable lab image library

Every publishable image owns a literal `build/` directory containing one
`Image.pkr.hcl`. The recipe declares its full logical name in `local.vm_name`
and its optional single parent in `local.vm_from`. An image that consumes files
outside its owning directory declares those library-relative paths in
`local.vm_input_paths`. The standalone builder under `tools/builder/` discovers
those directories, validates the resulting parent graph, calculates image
input hashes, and assigns CI layers 0 through 6. [`catalog.yaml`](catalog.yaml) retains
acceptance-test ownership and current workflow metadata; it does not define
image composition. The [durable library build contract](../docs/reusable-library.md)
defines discovery, dependency depth, names, and publication.

The Ubuntu root recipes follow the release image and its adjacent upstream
`SHA256SUMS` manifest together. Published roots are consumed by OCI manifest
digest; capability and L0 acceptance builds therefore receive a local parent
URL and checksum calculated by `vm`, rather than following a registry tag.

## CI publication and retention

The library build planner calculates a deterministic input hash for each
reusable image. It hashes the content, repository-relative path, and executable
mode of regular files in the image's owning directory, excluding `tests/` and
generated `output/` trees. It also hashes each explicitly declared
`local.vm_input_paths` tree and the calculated hash of the image's parent.
Changing one image therefore invalidates that image and its descendants, not
unrelated images. DHCP, NAT, and PXE declare `library/runtime` because they
install that shared runtime payload.

The NICo graph publishes `library/nico-deps`, `library/nico-images`, and
`library/nico` as separate fingerprinted artifacts, so consumers may select a
build-stage or fully deployed layer without rebuilding it. `library/nico-lab`
is an example-owned derivation, not a catalog image: its recipe intentionally
does not live beneath a literal `build/` directory, and the library acceptance
workflow does not discover or publish it.

Planner, workflow, acceptance catalog, and general `vm` source changes are not
image inputs by themselves. When shared builder semantics materially change
the produced image, the planner's input-hash domain must be bumped so every
artifact is intentionally invalidated. Test directories instead feed a
separate test fingerprint together with the shared library-test harness and
every image the test consumes.

The planner prints the complete per-image input set and composite hash for CI
logs and local diagnosis:

```sh
build/bin/library-builder --library-dir library inputs library/dhcp
build/bin/library-builder --library-dir library node library/dhcp input-hash
```

NVCR uses one flat repository per image beneath the configured organization or
team. Nested logical names replace `/` with `--` in that repository segment;
flat names retain their existing spelling. Every push to `main` starts the
library acceptance workflow. A normal run looks for the immutable
`inputs-<input-hash>` tag, builds and publishes only when that exact artifact
is absent, and records the returned OCI manifest digest. If the artifact
already exists, CI reuses its digest and runs the focused test only when the
test fingerprint requires it. Parent fingerprints are part of child
fingerprints, which makes a changed root rebuild every affected descendant.

Scheduled runs rebuild and retest the complete matrix. Manually dispatched runs
default to the same full validation and can disable it for selective
troubleshooting. A forced rebuild of an existing fingerprint publishes under a
run-specific immutable tag rather than replacing the canonical fingerprint
tag. Downstream image builds, composition tests, and L0 acceptance consume the
manifest receipts from that run, never a moving or assumed commit tag.

The repository does not publish mutable aliases and does not delete registry
artifacts. Registry-side retention policy determines how long fingerprint- and
run-tagged images and their manifests remain available; consumers that require
a particular retained artifact should record and use its manifest digest.

Build catalog images explicitly in parent-first order:

```sh
just library-list
just library-local-build ubuntu-26.04-amd64
just library-local-build dhcp
just library-local-build nat
just library-local-build pxe
```

The local helper uses `.state/` and the repository-built `vm` binary. It never
recursively builds or pulls a missing parent. Every image runs its checked-in
recipe, and `vm` resolves the recipe's `local.vm_from` from local image state.

Stacks consume the resulting library tags without attaching repository paths:

```yaml
version: "0.2"
name: lab
vms:
  gateway:
    image: library/nat
    env:
      NAT_CIDR: {value: 10.77.0.0/24}
    allow_egress: true
```

Runtime topology remains outside the artifact. The capability images consume
these VM environment values on first boot and reapply them on later boots:

| Image | Required VM environment | Purpose |
| --- | --- | --- |
| `library/bmc` | None until configured by a derived deployment | Supplies the AMD64 `bmc-mock` service boundary, pinned source/patch build recipe, and compiled virsh-to-vmd power shim. |
| `library/dhcp` | `DHCP_CIDR` | Configures a static service interface, serves offsets 10 through broadcast-minus-2, and forwards DNS through the configured upstream resolver. |
| `library/dpu` | None | Supplies the ARM64 NICo DPU guest layer: workload prerequisites, agent launcher units, writable HBN layout, and the compiled NVUE/flint QEMU shims. |
| `library/nat` | `NAT_CIDR` | Configures a static internal interface, exposes a forwarding resolver on that address, and masquerades through the DHCP-configured uplink. |
| `library/nico-deps` | None; build-stage image | Installs and initializes MicroK8s, its registry and required addons, and the NICo build/runtime toolchain. |
| `library/nico-images` | None; build-stage image | Clones NICo, builds the upstream Core, REST, Scout, DPU, DHCP, DNS, and Keycloak payloads, and retains them in the embedded registry. |
| `library/nico` | `NICO_ADMIN_MAC`, `NICO_FABRIC_MAC`, `NICO_ADMIN_ADDRESS` | Deploys the complete single-node NICo stack from `library/nico-images`. The current supported address is `192.168.49.250/24`; `NICO_NETWORK_MTU` defaults to 1500, which is also the current deployed topology's supported MTU. |
| `library/nico-lab` (example-only) | Same as `library/nico` | Adds the behavioral DPU disk, patched BMC mock, PXE payload, and NICo-local integration on top of the clean control plane. It is built explicitly by the example and is not published by library CI. |
| `library/pxe` | `PXE_CIDR` | Configures a static service interface and renders matching iPXE/autoinstall URLs. |

The network images render their checked-in `netplan.yaml.tmpl` during the
cloud-init configuration hook. Defaults retain the catalog convention while
each address remains independently configurable:

| Image | Optional address overrides | Default |
| --- | --- | --- |
| `library/nat` | `NAT_ADDRESS` | CIDR offset 1 with the CIDR prefix |
| `library/pxe` | `PXE_ADDRESS`, `PXE_GATEWAY`, `PXE_DNS_SERVER` | CIDR offsets 2, 1, and 3 respectively |
| `library/dhcp` | `DHCP_ADDRESS`, `DHCP_ROUTER`, `DHCP_DNS_SERVER`, `DHCP_UPSTREAM_DNS_SERVER`, `DHCP_BOOT_SERVER` | CIDR offset 3, offset 1, the DHCP address, the router, and offset 2 respectively |

Rendered plans replace the root image's catch-all DHCP configuration. DHCP is
enabled only on the NAT uplink; NAT's internal interface and the PXE and DHCP
service interfaces remain static across lease activity and reboots.

Every library image also accepts optional `VM_SSH_AUTHORIZED_KEY` on first
boot. When set to an Ed25519 public key, it atomically replaces the build-host
key for the `vm` account. Registry consumers use this to manage a pulled image
with their own state identity; the private key never enters the image or
registry.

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

The ARM root can use QEMU TCG on an x86_64 host for portable development and is
correspondingly slow. For performance, build and run arm64 roles on an arm64
lab host and x86_64 roles on an amd64 lab host, then pair the managed networks
that should remain one guest-visible L2. Catalogs remain host-local; use the
documented image export/import or registry workflow when another host needs an
image. The current BMC, DHCP, NAT, NICo, and PXE images select the amd64
root; the arm64 root is the parent of `library/dpu`.

The NICo recipes are grouped under `library/nico/`. The published control-plane
chain has four qcow layers: the Ubuntu root followed by the `deps/`, `images/`,
and `control-plane/` derivations. The example-only `lab/` derivation adds a
fifth qcow layer. OCI transport chunking is independent of these qcow backing
layers and may produce a different number of OCI blobs.

`deps/` produces `library/nico-deps` and initializes MicroK8s and the build
toolchain.
Its `microk8s_channel` image-build variable selects the versioned MicroK8s
channel; this is intentionally not a runtime cloud-init setting because the
snap and cluster are created in that layer.
`images/` produces `library/nico-images`, performs the expensive upstream
source clone and image builds once, stores every required payload in the
embedded registry, and retains the ARM64 Scout binary and exact resolved source
revision. `control-plane/` produces `library/nico`, applies the single-node
prerequisite configuration, and deploys the complete stack during image
construction. These first three derivations contain no behavioral DPU or
patched BMC payload. `lab/` produces the local `library/nico-lab` tag and adds
those example artifacts, including the PXE-served DPU disk. The example does
not clone NICo or build its upstream containers.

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

The deployed single-node profile currently bakes one internally consistent
address plan into its NICo values and Kubernetes resources:

| Purpose | Address or range |
| --- | --- |
| Admin network | `192.168.49.0/24` |
| Internal MetalLB pool | `192.168.49.200-192.168.49.220` |
| External MetalLB pool | `192.168.49.221-192.168.49.230` |
| Embedded registry and control-plane bridge | `192.168.49.250:32000` and `192.168.49.250/24` |
| BMC underlay | `192.168.50.0/24` |
| Fabric | `10.120.0.0/24` |

The MAC variables select whichever two runtime NICs back the admin and fabric
bridges; they are not baked into the image. The address and MTU variables are
exposed so cloud-init can construct those bridges, but changing only those
values does not rewrite the deployed MetalLB, Multus, DHCP, DNS, PXE, and NICo
site configuration. A derived image may support another plan by reconciling
all of those inputs together.

Multus gives selected NICo pods secondary interfaces on the guest-local
`nico-vm-admin` and `nico-vm-fabric` bridges. Those interfaces place DHCP, PXE,
BMC, API, and fabric traffic directly on the same guest-visible L2 networks as
the modeled systems; no host-side network export is part of this topology.

`library/nico` and `library/nico-lab` are debug/development images, not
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

The BMC layer packages an inert `bmc-mock` service unit, the exact public
`infra-controller` source pin and readable firmware-configuration patch under
[`library/bmc/bmc-mock`](bmc/bmc-mock), and the independent Go shim under
[`library/bmc/shims`](bmc/shims). A derived deployment supplies the OCI image
reference, hardware profile, machine role, instance index, DPU firmware tuple,
topology, and decision to enable the service. The service bind-mounts the
static shim into the pinned `bmc-mock` container as its `--virsh-path`. The
shim calls vm's existing AF_VSOCK power protocol directly and supports the
bounded virsh power surface only; boot override, virtual media, suspend,
resume, and NMI are not part of this layer's contract.

On x86_64, the ARM recipe and `vm` runtime use `cortex-a72` as the default TCG
CPU. QEMU 10's synthetic `max` CPU can leave AAVMF spinning before disk boot;
an explicit CPU selection is still honored. The ARM root gives its SSH
readiness probe 30 seconds per attempt so the same image remains usable when a
native host falls back to slower TCG. Both Ubuntu 26.04 roots rely on the
distribution's runtime-generated `sshd-vsock.socket` instead of carrying a
second socat bridge for guest management.

## Image tests

Library tests belong to the image that owns their contract. The catalog maps
each case to its ordinary `vm.yaml`, assertion-focused `test.sh`, and image
dependencies. The shared runner validates and starts the stack, runs assertions, and
always tears the stack down. A case may also provide `prepare.sh` to build a
test-owned fixture and export its Packer input before stack validation and
startup. A `requires-power-daemon` marker asks the runner to provide the
host-wide BMC power listener when the ambient daemon does not already own it:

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
just test-library network/pxe/services
just test-library roots/ubuntu-26.04-arm64/boots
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
To pull a missing image under an immutable tag explicitly from the CI registry,
supply the registry inputs and opt in:

```sh
NVCR_REPOSITORY=nvcr.io/<organization>/vm-integration \
VM_INTEGRATION_LIBRARY_TAG=<immutable-tag> \
VM_LIBRARY_TEST_PULL=1 \
VM_LIBRARY_TEST_STATE_DIR=.state/library-test-network-stack \
just test-library network-stack
```

The root and capability build jobs run their catalog-owned case independently.
The BMC case derives a fixture image from `library/bmc`, preloads a local
Redfish contract container, pairs it with an amd64 target, and verifies that an
authenticated `ForceRestart` changes the target guest's boot ID through the
production service runner and packaged virsh shim. The reusable layer owns the
source pin and patch; the configured deployment still supplies the built OCI
image reference.
After all publications succeed, the separate `network-stack` composition case
proves DHCP, NAT, PXE, DNS, and HTTP
interoperability across standalone images. These checks are library
acceptance in `.github/workflows/library-acceptance.yml`, not core L0
functional acceptance. The primary `getting-started` example and the core
`simple-pxe` case may consume the recipes. After the AMD64 root is published,
the library workflow records its OCI manifest digest and passes it to the
separately owned L0 workflow; L0 never selects the root through a mutable tag.
