<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Nested integration acceptance

This directory runs the repository-built `vm` binary inside disposable Linux
L1 hosts. The L1 hosts then run the VMs owned by each acceptance case. The
launcher is a non-root process in a privileged container; systemd, AppArmor,
KVM, and the nested `vm` installation are exercised inside the L1 VM, which
has its own kernel. Together the cases exercise the host-local lab resource
model and the guest-transparent L2 boundary between independently managed
hosts.

```text
NVIDIA nv-cpu-general Linux runner
└── non-root launcher container
    ├── Debian, Ubuntu, or Rocky L1 host
    │   ├── VMs owned by tests/simple-pxe
    │   ├── VMs owned by tests/power-control
    │   ├── VMs owned by tests/dynamic-network-attachments
    │   ├── live iproute2 exercised by tests/network-export
    │   └── two vm state directories owned by tests/network-pairing
    ├── parallel reusable-library build jobs → revision-tagged NVCR images
    ├── Ubuntu 26.04 L1 library suite
    │   └── pulled amd64/arm64 roots plus DHCP, DPU, NAT, and PXE capability VMs
    ├── Ubuntu 24.04 MicroK8s L1
    │   └── systemd-free runtime pod → two QEMU guests and two Multus networks
    ├── tests/network-pairing-multihost L1 topology
    │   ├── site A → node A
    │   ├── site B → node B
    │   └── unpaired site C → isolated node C
    ├── tests/registry-transfer L1 topology
    │   ├── registry host
    │   ├── builder host
    │   │   └── image build VM
    │   └── runner host
    │       └── pulled workload VM
    └── tests/release-install L1 topology
        └── clean release-candidate host
            └── imported workload VM
```

The current multi-L1 pairing case proves independent host state and flat guest
Ethernet across WireGuard/VXLAN. Its L1 hosts are currently amd64.
Architecture-native arm64-to-amd64 pairing is outside this harness's accepted
evidence contract.

## Requirements

- Linux amd64; reusable amd64 image-build jobs require KVM, while L1 acceptance
  can fall back to QEMU TCG when KVM is unavailable
- Docker
- `sudo` for the workflow's repository-binary AppArmor authorization
- at least 40 GiB of available memory and 100 GiB of thin-provisioned storage
- an NVCR repository and Docker-compatible credentials for it

## GitHub workflow

`.github/workflows/l1-acceptance.yml` is configured to publish the reusable
library through a multi-job build pipeline, then run one default L1 job for
each of the five supported OS bases plus one combined library job after every
push to `main` and every day from the current `main` branch. At most three
acceptance jobs run concurrently. The workflow also supports manual dispatch
and does not run for pull requests or merge queue groups.
The repository is enrolled in NVIDIA's `nv-cpu-general` runner group. The
workflow selects this group and its 64 GiB amd64 runner label:

```text
group: nv-cpu-general
label: linux-amd64-cpu16
```

The smaller `linux-amd64-cpu8` runner has 32 GiB and cannot satisfy the 40 GiB
acceptance minimum. Before checkout or credential access, the workflow proves
the selected runner is x86_64, exposes vhost-vsock and TUN, has the required
available memory and storage, and can use Docker. It records `nested-kvm` when
the runner exposes `/dev/kvm` and `tcg` otherwise. AWS nested virtualization
therefore improves execution speed but is not an acceptance prerequisite.

Configure the repository or organization with:

| Setting | Kind | Purpose |
| --- | --- | --- |
| `NVCR_REPOSITORY` | Actions variable | Repository prefix containing the L1 base artifacts, for example `nvcr.io/example/vm-integration` |
| `VM_INTEGRATION_L1_TAG` | Actions variable | Tag shared by the published L1 base artifacts; continuous `main` testing uses `latest` |
| `NGC_CLI_API_KEY` | Actions secret | NGC personal API key with pull and push access to the configured repository |

After checkout, the workflow installs `just`, builds the repository binary, and
runs `just setup-dev` to authorize that exact checkout for rootless networking.
It then creates an isolated Docker configuration, logs in as the standard
`$oauthtoken` NVCR username through standard input, never prints the credential,
logs out even after failure, and removes its exact per-run state directory.
Packer download and plugin caches are scoped to the ephemeral job workspace.

The reusable-library pipeline builds the amd64 and arm64 roots in parallel. A
four-cell matrix then builds DHCP, DPU, NAT, and PXE after pulling the required
architecture-specific parent. Every remote reference uses `github.sha` as its
immutable NVCR tag. All six L1 acceptance jobs depend on all six publications.
The library test pulls those images in the launcher and streams their verified
image chains into the nested test state, so registry credentials are never
copied into the L1 guest.

For pushes that change the L1 roots, bases, launcher, or build harness, the
workflow first rebuilds all L1 base artifacts and replaces their shared
`latest` tag in NVCR. Every acceptance job depends on that publication job, so
none tests an older rolling tag after an image-input change. Scheduled and
manually dispatched runs reuse the currently published tag. Workflow
concurrency serializes publication and consumption of the mutable tag. Exact
release qualification must instead set
`VM_INTEGRATION_L1_TAG` to an immutable candidate tag.

The L1 image templates leave QEMU acceleration unspecified. Packer therefore
uses KVM when it is available and falls back to TCG when the image-build runner
does not expose KVM. The templates also avoid the KVM-only `host` CPU model so
that the same image inputs work with either accelerator.

The launcher container is deliberately privileged and AppArmor-unconfined so
it can access KVM, TUN, and vhost-vsock. Run it only on the isolated ephemeral
acceptance worker. Ubuntu's host-level unprivileged-user-namespace policy still
applies, so the repository is mounted at the same absolute path inside the
launcher. That preserves the exact executable attachment installed by
`just setup-dev`; mounting it as `/workspace` would bypass the attachment and
break rootless networking.

The physical host's Docker credential directory is mounted read-only.
Credentials are used only by `vm image push` and `vm image pull`; they are not
copied into an L1 or written to test artifacts.

## L1 images

Each L1 image is a two-layer QCOW chain. The matching directory under `roots/`
builds a minimally bootstrapped 16 GiB cloud-image root. The directory under
`bases/` builds the provisioned 100 GiB L1 child on that managed parent:

```sh
vm --state-dir integration/.work/build/state build \
  -t integration/root-ubuntu-24.04 integration/roots/ubuntu-24.04
vm --state-dir integration/.work/build/state build \
  -t integration/l1-ubuntu-24.04 \
  --from integration/root-ubuntu-24.04 \
  integration/bases/ubuntu-24.04
vm --state-dir integration/.work/build/state image layers \
  integration/l1-ubuntu-24.04
```

The harness refuses to publish an L1 image unless `vm image layers` reports
exactly the root and child. The child build installs the runtime and
image-build dependencies needed by a nested host, configures DHCP on its
runtime Ethernet devices, and makes its known `vm` user a member of the `kvm`
group. Its cloud-init and provisioning own the guest partition and filesystem
growth from 16 GiB to 100 GiB. It authorizes the ordinary managed SSH key
supplied by `vm build`. A first-boot hook replaces that build-time key with the
ephemeral key of a different acceptance runner, making an NVCR-pulled image
usable without publishing a shared private key.

Set a tag and the repository that will contain one OCI artifact per L1 base:

```sh
export NVCR_REPOSITORY=nvcr.io/<organization>/vm-integration
export VM_INTEGRATION_TAG=<immutable-tag>
just --justfile integration/Justfile build-push
```

Immutable tags remain the default for manual publication. The continuous
`main` workflow intentionally sets `VM_INTEGRATION_PUSH_REPLACE=1` so it can
move `latest` after the two-layer check passes.

This publishes:

```text
${NVCR_REPOSITORY}/debian-13:${VM_INTEGRATION_TAG}
${NVCR_REPOSITORY}/ubuntu-22.04:${VM_INTEGRATION_TAG}
${NVCR_REPOSITORY}/ubuntu-24.04:${VM_INTEGRATION_TAG}
${NVCR_REPOSITORY}/ubuntu-26.04:${VM_INTEGRATION_TAG}
${NVCR_REPOSITORY}/rocky-10.2:${VM_INTEGRATION_TAG}
```

The Debian base pins an official Debian 13 `trixie` generic-cloud image and
uses the same nested-host dependency and device contract as the Ubuntu bases.
Its inclusion supplies direct evidence for the documented Debian automatic
setup tier.

The Rocky base uses Rocky's native `/usr/libexec/qemu-kvm` package and exposes
it as `qemu-system-x86_64`, the stable executable name expected by `vm` and the
Packer QEMU plugin. Its Packer build exposes the physical host CPU because
Rocky 10 requires the x86-64-v3 baseline. Rocky's repositories do not currently
ship the `qemu-system-aarch64` system emulator, so this L1 validates native
x86_64 guests; the Ubuntu L1s retain the cross-architecture tooling.

## Acceptance cases

Each test directory contains its stack files, Packer image directories, and
the `setup.sh`, `validate.sh`, and `destroy.sh` lifecycle used by the harness.

| Test | Live behavior established |
| --- | --- |
| `simple-pxe` | DHCP, PXE installation, nested guest boot, and vsock SSH |
| `library-images` | Both revision-tagged Ubuntu 26.04 roots are pulled from NVCR and boot on their declared ISA, every pulled capability image retains its two-layer chain, and DHCP, NAT, PXE, DNS, and HTTP behavior work together. |
| `k8s-vm-runtime` | MicroK8s inside one disposable Ubuntu L1 builds and deploys the Kubernetes runtime example, proves its container uses `vm-k8s-supervisor` without a systemd manager, verifies both guests across two Multus networks, replaces the pod, and verifies reconciliation. |
| `power-control` | Guest BMC requests over AF_VSOCK, durable `power_target` authorization, restart/off/on, and rejection of an unpaired guest |
| `dynamic-network-attachments` | Live x86_64/Q35 managed-NIC attach, guest discovery by MAC, bidirectional Ethernet traffic, idempotent machine-scoped reconciliation, restart-based detach, TAP cleanup, and attach retry |
| `network-export` | Real iproute2 veth publication, stable export identity, CLI propagation of a deliberate link-name collision, cleanup, and retry |
| `stack-network-link` | Format-0.3 stack ownership of two external L2 links, DHCP for multiple guest MACs across both prepared paths, isolation of an unlinked private network, idempotent link identity, and preservation of the external veths during teardown |
| `network-pairing` | Image export/import between independent state directories, WireGuard/VXLAN reconciliation, bidirectional guest traffic, and isolation of an unpaired network |
| `network-pairing-multihost` | WireGuard/VXLAN pairing between two independent lab hosts, distinct host identities, guest-transparent bidirectional L2 traffic, and isolation from a third unpaired host |
| `registry-transfer` | Three sibling L1 hosts: an authenticated Docker-compatible registry, an image builder/publisher, and an independent puller that boots the transferred image using Docker-format credentials |
| `release-install` | A fresh L1 host installs only the checksummed amd64 release archive, verifies build provenance, exercises full dependency and Packer-repository setup on Debian/Ubuntu, runs daemon setup plus `vm doctor`, exports and imports an L2 image between independent state directories, and verifies the imported workload's direct-process reconciliation across daemon replacement, logout, user-manager teardown, and L1 reboot |

The network-pairing case represents two hosts with two state directories in
one disposable L1. The pair uses distinct UDP ports on the L1 underlay, while
each managed network retains its own namespace and bridge. This exercises the
same offer/accept/complete tokens and privileged kernel runtime as separate
machines without requiring two L1 guests for every test cell.

The `k8s-vm-runtime` case contains an `l1-topology` marker and runs only in its
focused Ubuntu 24.04 selection because it requires nested KVM. The launcher
boots a single L1, copies the current repository binary plus the example and
library inputs, installs MicroK8s, and deploys the runtime pod.
Acceptance—not the example—owns the assertion that no systemd manager or
manager socket exists in that container. It then runs the example's functional
verifier before and after pod replacement. Select it through the standard L1
harness:

```sh
VM_INTEGRATION_BASES=ubuntu-24.04 \
VM_INTEGRATION_TESTS=k8s-vm-runtime \
just test-full
```

The network-pairing-multihost case contains an `l1-topology` marker. It boots
three sibling L1 machines on one underlay, installs `vm` independently on each,
and gives each nested state directory a distinct managed SSH identity. Site A
builds the test image and streams it through `vm image export` and `vm image
import` to sites B and C. A first-boot hook replaces the build-time SSH key with
the destination site's key. The test pairs only A and B, verifies traffic in
both directions, and proves C cannot reach either paired guest despite using
the same tenant address range locally.

The registry-transfer case contains an `l1-topology` marker, so the harness
runs its lifecycle from the launcher instead of inside the ordinary single L1.
It boots three sibling L1 machines on an isolated network. The builder builds
an L2 image and publishes it with `vm image push`; the runner uses `vm image
pull` and boots that exact image as its own L2. Both clients have only a
standard `$HOME/.docker/config.json`, proving the Docker credential fallback;
the test never calls `vm image login` and checks that no vm-owned credential
file exists. Builder and runner use different managed SSH identities; the
image's first-boot hook replaces the build-time key with the runner's key,
which proves that the independently pulled artifact is manageable by its new
owner. A loopback TCP forwarder on each client carries registry traffic to the
registry L1, preserving the product rule that plaintext registry connections
are accepted only through an explicit loopback endpoint.

The release-install case also contains an `l1-topology` marker. Before entering
the launcher container, the harness uses the production release builder and
verifier to create deterministic `1.0.0-integration` amd64 and arm64 archives
under the current run directory. A fresh L1 receives only those release files
and the case-owned image fixtures—never the launcher's development executable.
It verifies `SHA256SUMS`, extracts the amd64 archive, removes pre-provisioned
Packer and repository state on Debian/Ubuntu, installs the binary through full
`vm host setup`, verifies the repository-specific ASCII key and deb822 source,
registers its user daemon, runs `vm doctor`, builds and exports one image,
imports it into an independent state directory, and exercises the imported VM
lifecycle. The validation records stable machine and network process identities,
proves daemon restart and `vm setup --uninstall` preserve active runtimes,
proves a replacement daemon prunes a validated dangling command worker, proves
lingering preserves runtimes across an ordinary logout, and proves explicit
user-manager teardown and L1 reboot stop them without automatic restart. It
also proves that later runtime starts receive new strong process identities.
Rocky remains on the documented manual dependency path. The checked-in case
automates the release-artifact smoke contract; an accepted run from the exact
release-candidate revision remains the qualification evidence.

The harness uses `VM_INTEGRATION_SOURCE_REVISION` as the candidate's linked
revision when it is a hexadecimal source ID; otherwise it uses an explicit
integration sentinel. Release qualification may override
`VM_INTEGRATION_RELEASE_VERSION`, `VM_INTEGRATION_RELEASE_BUILD_TIME`, and
`VM_INTEGRATION_RELEASE_SOURCE_EPOCH` with the exact candidate metadata.

## Run the matrix

The local default run pulls all five L1 images and executes every default test
case in each one, sequentially:

```sh
NVCR_REPOSITORY=nvcr.io/<organization>/vm-integration \
VM_INTEGRATION_TAG=<immutable-tag> \
just test-full
```

CI selects one base per default job and runs up to three jobs at once. Tests
within a selected OS remain sequential. This keeps the local command simple
while avoiding repeated L1 setup for a per-test job matrix.

The reusable image library has one combined acceptance case on Ubuntu 26.04,
which supplies the supported aarch64 firmware and TCG tools:

```sh
NVCR_REPOSITORY=nvcr.io/<organization>/vm-integration \
VM_INTEGRATION_TAG=<immutable-tag> \
VM_INTEGRATION_LIBRARY_TAG=<source-revision> \
VM_INTEGRATION_BASES=ubuntu-26.04 \
VM_INTEGRATION_TESTS=library-images \
just test-full
```

The command pulls and boots `library/ubuntu-26.04-amd64`,
`library/ubuntu-26.04-arm64`, `library/dhcp`, `library/dpu`, `library/nat`, and
`library/pxe`. Override `VM_INTEGRATION_BASES` only when the selected L1 has
equivalent ARM emulation and firmware support. The library case is
intentionally absent from the default `test-full` selection, while ordinary
cases may consume library images. `simple-pxe` does so to prove the shared
DHCP, NAT, and PXE recipes in a complete installer flow.

The library suite is accepted green on its Ubuntu 26.04 L1 runner. The arm64
root and DPU capability boot under QEMU 10 TCG with the portable `cortex-a72`
CPU. The amd64 root and capabilities use nested KVM when the L1 exposes it and
fall back to TCG otherwise. The suite proves both roots' runtime-generated
`sshd-vsock.socket`, all six pulled image identities, two-layer capability
ancestry, the DPU package/shim/agent-unit boundary, and the live DHCP, NAT, PXE, DNS,
and HTTP contracts.
Remaining migration and publication work is tracked in the
[reusable-library roadmap](../TODO/reusable-image-build-components.md).

Select one or more space-separated bases or tests while diagnosing a failure:

```sh
VM_INTEGRATION_BASES=ubuntu-24.04 \
VM_INTEGRATION_TESTS=simple-pxe \
just test-full
```

`VM_INTEGRATION_USE_LOCAL=1` skips the registry pull and uses L1 images already
present in the isolated integration state. For the `library-images` selection,
the six library tags must also exist in `.state/`; set
`VM_INTEGRATION_LIBRARY_STATE_DIR` to select another local catalog. This mode
is intended for the immediate build-then-test development loop.

Set `VM_INTEGRATION_PACKER_LOG=1` to include nested Packer debug output while
diagnosing an L2 image build failure.

Every run uses `integration/.work/<run-id>/`. Cleanup targets only the stack
and state directory owned by that run. Test teardown is attempted after every
setup or validation result, and then the disposable L1 stack is destroyed.

The harness writes owner-only evidence under
`integration/.work/<run-id>/results/`. Each `<base>--<test>.json` record uses
schema `vm.integration.result/v1` and identifies the source revision, complete
structured `vm` build identity and supported formats, L1 source reference,
imported vm image identity, topology, acceleration, start/finish time, failed
phase, and cleanup result. `manifest.json` uses schema
`vm.integration.run/v1`, records the requested matrix and overall outcome, and
embeds the sorted per-cell records. Publication uses a temporary file, file and
directory sync, and atomic rename.

The record's `acceleration` value describes the outer L1 execution mode:
`nested-kvm` when the runner exposes KVM and `tcg` otherwise. It does not claim
that every nested L2 guest uses the same accelerator. In the library suite,
the aarch64 root always uses TCG; native amd64 L2 guests use KVM when the L1
exposes it and fall back to TCG otherwise. The case validates each root's
actual guest ISA from inside that guest. Per-L2 acceleration telemetry is not
part of the accepted v1 evidence schema.

Scheduled GitHub runs supply the exact source revision and retain the result
directory as a workflow artifact for 30 days, including after a failed matrix.
Manual runs without `VM_INTEGRATION_SOURCE_REVISION` explicitly record
`unknown`; callers that need auditable evidence must provide it. An immutable
NVCR reference and the verified imported image identity are both retained.

## Evidence boundary

The current harness reports through command output and the versioned result
manifests above. `VM_INTEGRATION_KEEP_FAILED=1` may retain the exact failed
run for diagnosis. Bounded redacted failure bundles, per-L2 acceleration
records, and an architecture-native arm64-to-amd64 paired-host cell are not
required by this acceptance tier. A green scheduled or manual run is useful
non-gating example evidence, but it is not part of core vm 1.0 qualification.
