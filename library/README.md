<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Reusable lab image library

Each directory in this tree is an ordinary Packer image recipe built through
`vm image build`. Recipes declare their direct parent in `Image.pkr.hcl`; `vm`
resolves that name only from the selected local image catalog. It never builds,
pulls, or searches for a missing parent automatically.

The Ubuntu root recipes follow the release image and its adjacent upstream
`SHA256SUMS` manifest together. Published roots are consumed by OCI manifest
digest; capability and L0 acceptance builds therefore receive a local parent
URL and checksum calculated by `vm`, rather than following a registry tag.

## CI publication and retention

The library acceptance workflow calculates a deterministic input fingerprint
for both Ubuntu roots and the BMC, DHCP, DPU, NAT, NICo, and PXE capability
images. An image fingerprint covers its recipe-owned build inputs, its parent
fingerprint, the repository-built `vm` implementation, the launcher, shared
build orchestration, environment preparation, and workflow behavior. Test
directories are excluded from image fingerprints and instead feed a separate
test fingerprint together with the shared library-test harness and every image
the test consumes.

NVCR uses one flat repository per image beneath the configured organization or
team. A normal run looks for the immutable `inputs-<fingerprint>` tag, builds
and publishes only when that exact artifact is absent, and records the returned
OCI manifest digest. Successful test fingerprints are retained independently,
so a test-only change reruns the affected test against digest-pinned images
without rebuilding them. Parent fingerprints are part of child fingerprints,
which makes a changed root rebuild every affected descendant.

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

Build the Ubuntu root before its capability images:

```sh
vm --state-dir .state image build \
  -t library/ubuntu-26.04-amd64 \
  ./library/roots/ubuntu-26.04-amd64

# Optional ARM root for ARM-specific capability images.
vm --state-dir .state image build \
  -t library/ubuntu-26.04-arm64 \
  ./library/roots/ubuntu-26.04-arm64

vm --state-dir .state image build -t library/bmc ./library/bmc
vm --state-dir .state image build -t library/dhcp ./library/dhcp
vm --state-dir .state image build -t library/dpu ./library/dpu
vm --state-dir .state image build -t library/nat ./library/nat
vm --state-dir .state image build -t library/nico ./library/nico
vm --state-dir .state image build -t library/pxe ./library/pxe
```

Stack format 0.2 can own the capability builds while keeping the parent step
explicit:

```yaml
version: "0.2"
name: lab
vms:
  gateway:
    image:
      tag: library/nat
      build:
        path: ./library/nat
    env:
      NAT_CIDR: {value: 10.77.0.0/24}
    allow_egress: true
```

Run `vm stack up --build` to request that build and deploy it. Omitting `tag`
would infer `lab/gateway`; use an explicit shared tag such as `library/nat`
when multiple stacks should publish the same recipe name. Plain `vm stack up`
never invokes Packer in format 0.2.

`vm build` remains a compatible spelling of `vm image build`. A recipe without
`local.vm_from` may receive a parent through `--from`; do not supply `--from`
when the recipe already declares its parent.

Build arguments map directly to Packer variables and are repeatable. For
example, a reviewed mirror can replace the PXE installer source:

```sh
vm --state-dir .state image build -t library/pxe \
  --arg 'ubuntu_iso_url=https://mirror.example/ubuntu-26.04-live-server-amd64.iso' \
  --arg 'ubuntu_iso_checksum=sha256:REVIEWED_DIGEST' \
  ./library/pxe
```

Use `--arg` only for non-confidential artifact inputs: command-line arguments
may be retained by the invoking shell. Runtime topology remains outside the
artifact. The capability images consume these VM environment values on first
boot and reapply them on later boots:

| Image | Required VM environment | Purpose |
| --- | --- | --- |
| `library/bmc` | None until configured by a derived deployment | Supplies the AMD64 `bmc-mock` service boundary, pinned source/patch build recipe, and compiled virsh-to-vmd power shim. |
| `library/dhcp` | `DHCP_CIDR` | Configures address offset 3, serves offsets 10 through broadcast-minus-2, and forwards DNS to the NAT gateway at offset 1. |
| `library/dpu` | None | Supplies the ARM64 NICo DPU guest layer: workload prerequisites, agent launcher units, writable HBN layout, and the compiled NVUE/flint QEMU shims. |
| `library/nat` | `NAT_CIDR` | Configures address offset 1, exposes a forwarding resolver on that address, and masquerades through the interface that already owns the default route. |
| `library/nico` | None | Supplies a 150 GiB AMD64 NICo control-plane VM with first-boot MicroK8s, DNS, hostpath storage, Helm, the community addon repository, and Multus. |
| `library/pxe` | `PXE_CIDR` | Configures address offset 2 and renders matching iPXE/autoinstall URLs. |

Every library image also accepts optional `VM_SSH_AUTHORIZED_KEY` on first
boot. When set to an Ed25519 public key, it atomically replaces the build-host
key for the `vm` account. Registry consumers use this to manage a pulled image
with their own state identity; the private key never enters the image or
registry.

DHCP and PXE use the first non-loopback NIC as their internal network. NAT
identifies its uplink from the existing IPv4 default route, then uses another
non-loopback NIC as its internal network. If no default route exists, NAT falls
back to the first NIC as internal and the second as uplink. Set
`NAT_INTERNAL_INTERFACE` and `NAT_UPLINK_INTERFACE` to override that detection.
Derived recipes may replace these defaults while retaining the package and
service layer. Each configurable network capability installs a small oneshot
unit after its initial configuration. On later boots that unit reapplies the
runtime environment, restores interface addresses and routes, restarts the
relevant services, and emits a fresh readiness marker.

The ARM root can use QEMU TCG on an x86_64 host for portable development and is
correspondingly slow. For performance, build and run arm64 roles on an arm64
lab host and x86_64 roles on an amd64 lab host, then pair the managed networks
that should remain one guest-visible L2. Catalogs remain host-local; use the
documented image export/import or registry workflow when another host needs an
image. The current BMC, DHCP, NAT, NICo, and PXE recipes select the amd64 root;
the arm64 root is the parent of `library/dpu`.

The `library/nico` artifact intentionally does not contain an initialized
MicroK8s data directory or any NICo workload. Its final VM installs MicroK8s
from the recipe's `1.32/stable` default channel on first boot, generates a
unique cluster CA, administrator identity, and dqlite state, then enables the
addons required by the NICo lab. This first boot requires egress and can take
several minutes. Override the initial install channel with the non-secret
`microk8s_channel` image build argument or `NICO_MICROK8S_CHANNEL` guest
environment. An existing installation is never refreshed implicitly on a
later boot.

The image assigns 8 vCPUs, 16 GiB of memory, and a sparse 150 GiB disk to final
VMs. It generates `/home/vm/.kube/config` with owner-only permissions and
installs `kubectl` and `helm` entrypoints, allowing NICo deployment tooling to
target the VM over SSH. Site credentials, registry trust, NICo images, and
NICo resources remain deployment inputs and are never baked into the image.

Run a standalone control-plane target with egress and wait for MicroK8s:

```sh
vm --state-dir .state run --name nico --allow-egress \
  --wait-ready --ready-timeout 45m library/nico
vm --state-dir .state shell nico -- kubectl get nodes
```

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

Library tests belong to the image that owns their contract. Each case contains
an ordinary `vm.yaml`, an `images` list, and an assertion-focused `test.sh`.
The shared runner validates and starts the stack, runs the assertions, and
always tears the stack down. A case may also provide `prepare.sh` to build a
test-owned fixture and export its Packer input before stack validation and
startup. A `requires-power-daemon` marker asks the runner to provide the
host-wide BMC power listener when the ambient daemon does not already own it:

```text
library/pxe/tests/services/
├── images
├── vm.yaml
└── test.sh
```

List and run cases from the repository root:

```sh
just test-library-list
just test-library bmc/redfish-power
just test-library nico/microk8s
just test-library pxe/services
just test-library roots/ubuntu-26.04-arm64/boots
```

Tests use images already present in `.state` by default. Select another local
catalog with `VM_LIBRARY_TEST_STATE_DIR`. Set
`VM_LIBRARY_TEST_KEEP_FAILED=1` to retain a failed stack and its runtime logs
for diagnosis; clean up that exact stack through `vm stack down` afterward.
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

The root and capability build jobs run their colocated case independently.
The BMC case derives a fixture image from `library/bmc`, preloads a local
Redfish contract container, pairs it with an amd64 target, and verifies that an
authenticated `ForceRestart` changes the target guest's boot ID through the
production service runner and packaged virsh shim. The reusable layer owns the
source pin and patch; the configured deployment still supplies the built OCI
image reference.
After all publications succeed, the separate `network-stack` composition case
proves DHCP, NAT, PXE, DNS, and HTTP interoperability. These checks are library
acceptance in `.github/workflows/library-acceptance.yml`, not core L0
functional acceptance. The primary `getting-started` example and the core
`simple-pxe` case may consume the recipes. After the AMD64 root is published,
the library workflow records its OCI manifest digest and passes it to the
separately owned L0 workflow; L0 never selects the root through a mutable tag.
