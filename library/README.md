<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Reusable lab image library

Each directory in this tree is an ordinary Packer image recipe built through
`vm image build`. Recipes declare their direct parent in `Image.pkr.hcl`; `vm`
resolves that name only from the selected local image catalog. It never builds,
pulls, or searches for a missing parent automatically.

Build the Ubuntu root before its capability images:

```sh
vm --state-dir .state image build \
  -t library/ubuntu-26.04-amd64 \
  ./library/roots/ubuntu-26.04-amd64

# Optional ARM root for ARM-specific capability images.
vm --state-dir .state image build \
  -t library/ubuntu-26.04-arm64 \
  ./library/roots/ubuntu-26.04-arm64

vm --state-dir .state image build -t library/dhcp ./library/dhcp
vm --state-dir .state image build -t library/dpu ./library/dpu
vm --state-dir .state image build -t library/nat ./library/nat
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
| `library/dhcp` | `DHCP_CIDR` | Configures address offset 3, serves offsets 10 through broadcast-minus-2, and forwards DNS to the NAT gateway at offset 1. |
| `library/dpu` | None | Supplies the generic ARM64 DPU workload prerequisites: Open vSwitch, Podman, OpenSSL, curl, and TPM2 runtime libraries. |
| `library/nat` | `NAT_CIDR` | Configures address offset 1, exposes a forwarding resolver on that address, and masquerades through the interface that already owns the default route. |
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
image. The current DHCP, NAT, and PXE recipes select the amd64 root; the arm64
root is the parent of `library/dpu`.

The DPU layer is deliberately a generic workload base, not a BlueField
simulator. It does not contain NICo agents, hardware or firmware shims, DPU
identity, credentials, control-plane defaults, network topology, or readiness
claims about physical acceleration. Consumers own those product- and
lab-specific pieces in their derived recipes.

Development sources for the independent NVUE and flint behavioral boundaries
live under [`library/dpu/shims`](dpu/shims). Keeping the source beside the DPU
library makes derived images reproducible without installing either shim into
the generic image. Each component has its own implementation and tests; the
NICo-local child image explicitly cross-builds and installs both.

On x86_64, the ARM recipe and `vm` runtime use `cortex-a72` as the default TCG
CPU. QEMU 10's synthetic `max` CPU can leave AAVMF spinning before disk boot;
an explicit CPU selection is still honored. The ARM root gives its SSH
readiness probe 30 seconds per attempt so the same image remains usable when a
native host falls back to slower TCG. Both Ubuntu 26.04 roots rely on the
distribution's runtime-generated `sshd-vsock.socket` instead of carrying a
second socat bridge for guest management.

## Full-system acceptance

Run the dedicated nested suite to boot every published recipe, verify the root
architectures and image ancestry, exercise the generic DPU package/service
contract, and exercise the live DHCP, NAT, PXE, DNS, and HTTP contracts:

```sh
NVCR_REPOSITORY=nvcr.io/<organization>/vm-integration \
VM_INTEGRATION_TAG=<immutable-l1-tag> \
VM_INTEGRATION_LIBRARY_TAG=<source-revision> \
VM_INTEGRATION_BASES=ubuntu-26.04 \
VM_INTEGRATION_TESTS=library-images \
just test-full
```

CI builds the amd64 and arm64 roots in parallel, then builds DHCP, DPU, NAT,
and PXE in a four-cell matrix under an immutable source-revision tag. The L1
suite starts only after all six publications succeed, pulls each image from
NVCR, and exercises them together on an Ubuntu 26.04 host with nested KVM and
the aarch64 TCG/firmware dependencies.
`simple-pxe` in the ordinary `just test-full` matrix consumes the shared DHCP,
NAT, and PXE recipes. The primary `getting-started` example consumes the Ubuntu
root directly and the shared DHCP and NAT recipes. The build matrix and L1
suite together prove both root architectures, every capability's two-layer
ancestry, the generic DPU boundary, and all live service contracts. Follow the
[reusable-library roadmap](../TODO/reusable-image-build-components.md) for the
remaining example migrations and publication decisions.
