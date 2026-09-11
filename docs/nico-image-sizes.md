<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo DPF image sizes

The rebuilt AMD64 final lab chain occupies **55.21 GiB of allocated host
storage**. Fixing final capture cleanup reduced it from **67.99 GiB**, a
**12.77 GiB (18.8%) reduction**, with all four parent layers unchanged.
Its complete gzip-compressed `.vmi` export is **29.73 GiB**, a **23.0% reduction**
from **38.63 GiB**. Startup, registry integrity, restart, and offline Core
recreation checks passed. Allocation and compressed export size are distinct
measurements.

An audit on 2026-09-11 of the local AMD64 library images found that removing
PXE build caches and duplicate outputs reduced the payload guest's filesystem
usage from **16.97 GiB to 11.53 GiB**, a **5.44 GiB (32.1%) reduction**.
The published boot payloads and container registry layer references were
unchanged. A second cleanup reclaimed **1.89 GiB** from the embedded registry by
removing its intermediate build container. These measure cleanup in disposable
VMs. A subsequent local rebuild measured the payload layer at **5.83 GiB
allocated**, down from **12.93 GiB**. Its complete three-layer chain fell from
**18.36 GiB to 10.91 GiB (40.6%)**. Compressed OCI transfer savings have not been
measured.

The audited `library/nico-images-amd64:latest` artifact was
`sha256:2f38da3a37e73d9d24f8b89f5b5f58c94570f8617a68a255983dec5afe795d47`,
containing NICo revision `cefabca687c50384d52161eea744349b947fb7ba`.

## Local rebuild measurements

The AMD64 dependency, payload, and DPF images were rebuilt from the same pinned NICo
revision, using the installed client matching the host daemon. Allocation was
measured on the captured artifacts with filesystem block counts:

| Layer | Original allocation | Rebuilt allocation |
| --- | ---: | ---: |
| Ubuntu root | 2.56 GiB | 2.56 GiB |
| NICo dependencies | 2.87 GiB | 2.52 GiB |
| NICo payloads | 12.93 GiB | 5.83 GiB |
| NICo DPF control plane | 28.30 GiB | 22.36 GiB |
| Four-layer chain | 46.66 GiB | 33.27 GiB |

The dependency artifact is
`sha256:02a99808fff057e5b5dd703cb6afa67e859009ee5b5eb34d1b2d660d3a5e1576`;
the payload artifact is
`sha256:3f0846cb25080a34e55695557a8ca7d24ebf62771339c36f84a4dd3b7b14b0d7`.
The DPF artifact is
`sha256:2489f1be7dc8b797097294edcf96171a72942ddade22da4700bd2575835bf090`.
The root digest is unchanged. The payload's logical QCOW2 length is still
79.25 GiB; its sparse allocation is 5.83 GiB. The rebuild also refreshes external
packages, so the measured difference is not a bit-reproducible attribution to
individual cleanup steps.

These rebuilt tags are in the separate local catalog
`/home/awrenn/.config/vm/nico-rebuild-20260911`. The existing default catalog was
schema 33 while the matching installed client/daemon supported schema 32.
The normal CLI transferred the parent chain into the separate schema-32
catalog, preserving its artifact digests. The existing database and host
daemon were not downgraded or replaced.

The dependency VM test passed. The payload boot and embedded-file checks
passed; an initial registry-walk timeout was followed by a successful diagnostic
walk of all 24 repositories, 62 manifests, and 391 blob references. The unchanged
normal payload test then passed, including removal of its VM and temporary
daemon. The DPF VM test passed Core/REST readiness, DPF resources and operators,
and runtime networking after restart. Its stale activation assertions were
aligned with upstream provisioning, and it now waits for first boot to finish
before asserting its completion markers. A separate read-only check verified
the enabled discard policy, zero Core compressed-layer retention references,
and the retained committed snapshot. The final lab rebuild and runtime
checks completed. All test VMs, networks, and temporary daemons were removed.
Raw measurements and diagnostic records are in
`build/nico-rebuild-20260911/`.

| Final lab measurement | Original image | Before final capture cleanup | Rebuilt image |
| --- | ---: | ---: | ---: |
| Child layer allocation | 8.60 GiB | 34.71 GiB | 21.94 GiB |
| Complete five-layer allocation | 55.26 GiB | 67.99 GiB | 55.21 GiB |
| Complete gzip `.vmi` export | Not measured | 38.63 GiB | 29.73 GiB |

The final artifact is
`sha256:734730e0437352811f09f7d36f5053c304f46ea4f69ca4e50450137671326019`.
Its child allocation is 23,558,541,312 bytes and the complete chain is
59,286,179,840 bytes. The intermediate artifact was
`sha256:b92d41f6523c7b717e55ae3a5f0829de5418e4815e9d7378784919dff4062860`.
The intermediate export measured 41,481,768,898 gzip bytes; the final export
measured 31,926,370,912 bytes. Both were streamed through the normal CLI into
a byte counter without retaining duplicate archives. These exports preserve
all five layers. Flattened export size and OCI registry transfer size have not
been measured, and no images were published to an external registry.

The original final image lacked the combined `nico-local-pxe-artifacts` tag
containing the DPU and host install images. The newer recipe also unpacks those
payloads and validates the DPF BFB during construction. Its total therefore
cannot be used as a controlled cleanup comparison against the original image.
The intermediate and final rebuilds contain those additional payloads. The
final rebuild also refreshes four helper binaries to match their source; all
62 frozen build inputs were verified unchanged through capture.

The intermediate image's MicroK8s compressed content store was approximately
**1 MiB**, while unpacked snapshots occupied **30.31 GiB**. The discard policy
removes compressed-layer retention, while preserving the unpacked snapshots
needed to start containers.

The final image passed startup and SHA-256 verification of all 182 referenced
blobs across 25 registry repositories (8,931,382,949 bytes). With the embedded
registry stopped and confirmed unreachable, a newly created Core pod executed
both its API and admin CLI binaries from the retained snapshot. A full VM
restart changed its boot ID; Core, REST, and published services recovered, and
offline Core recreation passed again.

Before and after restart, containerd content allocation was identical at
1,015,808 bytes, registry allocation was identical at 8,939,646,976 bytes,
and Core had zero compressed-layer retention references with the same
committed snapshot. Remaining registry/containerd overlap was 119,549 logical
bytes of metadata. The updated DHCP relay also became ready successfully.

The local smoke harness initially waited for a `/run` marker after restart,
but that marker is written only by cloud-init's first-boot command. The
remaining checks completed through `finish-restart-smoke.sh` against actual
service readiness, and the harness now uses that criterion after restart.
This validation did not run full DPF fleet acceptance or rebuild and boot a
separate ARM64 library chain.

The finalizer now waits for deployment pods to terminate and for kubelet to
remove their temporary storage before capture. It also deletes temporary
`.vmi` archives before the final trim. Previously, the trim preceded archive
deletion, and forced pod deletion did not establish that their storage was
gone. Pod-volume copies are recreated at application startup, so this saving
applies to captured artifact storage; running VMs still need space for those
copies. A subsequent build reached BFB validation but stopped because the REST
site was not `Registered` when host-OS configuration began. The helper now
waits up to five minutes for registration before making any mutations, bounds
each HTTP request, renews its access token before expiry, and reports the last
observed status on timeout. Its regression covers recovery from a pending
registration, refusal to proceed when registration does not settle, short
token lifetimes, and failed token renewal. The successful rebuild passed BFB
validation, host-OS configuration, application shutdown, storage cleanup, and
final trim before capture.
The fixture regression covers delayed storage cleanup, failed termination,
surviving pods, leftover storage, and archive deletion before trim:

```sh
bash examples/nico-local-dpf/tests/image-cleanup/test.sh
```

Flavor configuration now allows an API shutdown already in progress to finish
within the pod's configured grace period plus 60 seconds. Its regression checks
that bound and refusal to change flavors while a pod survives. The normal DPF
test and a disposable VM flavor-configuration check passed after these fixes.

## Distinguish the size measurements

The local image chain before cleanup had these per-layer sizes:

| Layer | Logical QCOW2 file length | Allocated host storage |
| --- | ---: | ---: |
| `library/ubuntu-26.04-amd64` | 2.56 GiB | 2.56 GiB |
| `library/nico-deps-amd64` | 3.13 GiB | 2.87 GiB |
| `library/nico-images-amd64` | 78.59 GiB | 12.93 GiB |
| `library/nico-dpf-amd64` | 28.41 GiB | 28.30 GiB |
| `nico-local-dpf/control-plane` | 17.32 GiB | 8.60 GiB |

`vm image list` reports logical file length. Filesystem allocation was measured
using `stat` block counts. Guest filesystem usage was measured with `df -B1 /`.
The guest disk's virtual capacity is a separate value: 220 GiB. Compressed OCI
blob sizes are another separate measurement; neither logical file length nor
host allocation establishes transfer size. The archive writer gzip-compresses
`.vmi` exports and OCI transport layers; the allocation table measures local
QCOW2 files before that transport packaging.

Use `vm image layers IMAGE` to identify a chain. Shared layers only count once
when calculating the storage required by multiple library images.

## Implemented cleanup

The source-owned PXE build uses bind-mounted caches that survive Docker's
existing cleanup. It also leaves generated boot files in the source tree after
copying the published bundle into `/usr/share/nico/boot-artifacts/x86_64`.

| Removed build files | Allocated guest space before cleanup |
| --- | ---: |
| `/var/cache/nico-x86-pxe/cargo` | 1.422 GiB |
| `/var/cache/nico-x86-pxe/sccache` | 1.314 GiB |
| `/opt/nico/pxe/.mkosi-package-cache` | 1.033 GiB |
| `/opt/nico/pxe/static/blobs/internal/x86_64` | 1.673 GiB |

[`cleanup-x86-pxe.sh`](../library/nico/images/cleanup-x86-pxe.sh) compares all
three published x86 boot files with the generated originals before deleting
anything. Missing, empty, or different published artifacts stop cleanup. The
source checkout, mkosi profiles, iPXE source, ARM Scout executable, and
published x86 bundle are retained. The lab builds its own ARM installers from
those source inputs.

Cleanup runs immediately after the x86 bundle is built. Besides reducing the
payload image, it prevents the later lab build's PXE source copy from carrying
another 2.71 GiB of package cache and generated output. That isolated child
layer saving is inferred from the copy workflow; it was not measured separately
from the other changes in the rebuilt lab.

Validation included:

- A fixture regression checking removal, preservation of source/caller data,
  and refusal to clean an incomplete or different published bundle.
- The library payload checks failing on the original VM and passing after
  cleanup, including registry service/chart availability and retained inputs.
- Identical SHA-256 hashes for the ARM Scout executable and all three published
  x86 boot files before and after cleanup.
- Identical registry tag-to-layer mappings before and after cleanup.

The disposable VM was removed after validation. That initial experiment did
not replace existing tags; the subsequent local rebuild measurements are
recorded above. A complete DPF fleet acceptance run is separate from these
image and storage checks.

Run the fixture regression without starting a VM:

```sh
bash library/nico/images/tests/payloads/test-cleanup-x86-pxe.sh
```

## Implemented registry cleanup

[`cleanup-build-registry.sh`](../library/nico/images/cleanup-build-registry.sh)
runs after all image and chart pushes in both architecture recipes. It stops
the serving registry and waits for its pods to terminate. A temporary Kubernetes
job reuses the deployment's registry image and persistent storage, removes only
`nico/nico-buildcontainer` repository metadata, and runs the registry's garbage
collector. Removing the whole builder repository includes untagged builder
revisions left by retries.

The collector retains other repositories' untagged manifests: platform
manifests and attestations can be referenced by digest from an image index.
Shared blobs are reclaimed only when no remaining manifest references them.
The registry stays offline during collection, as required by
[Distribution's garbage-collection documentation](https://distribution.github.io/distribution/about/garbage-collection/).

The finalizer removes the job with foreground deletion before restoring the
registry, including after job failures or interrupted requests. If job deletion
cannot confirm that the collector stopped, the finalizer fails and keeps the
registry offline to prevent concurrent writes. It refuses an existing cleanup
job or an unexpected registry deployment/storage layout before changing state.

On the same original AMD64 payload image, registry storage decreased from
**4.592 GiB to 2.704 GiB**: **1.887 GiB (41.1%)** reclaimed. This is additional
to the PXE cleanup measured above. The test added a builder reference sharing
168 MiB of runtime blobs before collection, so shared-layer retention was
exercised explicitly.

All 24 retained repositories had identical tags, manifest digests, and blob
descriptors after cleanup. SHA-256 checks passed for all 168 unique retained
blobs (2,896,013,880 bytes), including configs, image layers, and chart payloads.
The library payload verifier now traverses tagged indexes and checks their
manifests and blob availability, as well as rejecting a retained build
container. Fixture regressions cover collector failure, ambiguous job creation,
failed shutdown/deletion/restoration, repeat cleanup, and preservation of other
repository metadata and shared blobs.

The real-registry payload check failed when a builder reference was
reintroduced, then passed after the finalizer ran again. The second collection
removed no blobs, and all retained repository references still matched.

Run the lifecycle fixture regression without starting a VM:

```sh
bash library/nico/images/tests/payloads/test-cleanup-build-registry.sh
```

These real-registry checks used the installed MicroK8s registry image,
`registry:2.8.1`, in a disposable AMD64 VM. ARM64 uses the same finalizer but has
not received a separate VM test. The subsequent AMD64 payload rebuild includes
this cleanup and passed its normal VM test. No images have been published to
an external registry.

## Registry and containerd overlap in the final control plane

A disposable copy of the existing `nico-local-dpf/control-plane:latest` image
was inspected on 2026-09-11. Its top artifact was
`sha256:07bf1f4146e87b0886147121c5b89e065072d53071f070300ac34ce2e12b9f43`.
This original image does not include either cleanup above. These are allocated
guest filesystem measurements after boot, not rebuilt QCOW2 or transfer sizes:

| Store | Allocated space | Purpose |
| --- | ---: | --- |
| Embedded registry | 7.54 GiB | Image/chart distribution, including local PXE artifacts |
| MicroK8s containerd content | 6.34 GiB | Downloaded manifests, configs, and compressed layers |
| MicroK8s overlayfs snapshots | 20.79 GiB | Unpacked image layers and container writable snapshots |

Comparing registry and containerd blob digests found **113 matching blobs**
with **2.53 GiB** allocated in each store. Both copies of every matching blob
passed SHA-256 verification and occupied different filesystem inodes. Shared
layers within each store were counted once. The registry and containerd are
separate content stores; digest identity does not deduplicate across them.

NICo Core accounts for **2.09 GiB** of this compressed overlap. Its 17 unpacked
layer snapshots total approximately **9.3 GiB**, using the rounded sizes from
`microk8s ctr snapshots usage`; one layer alone is 8.4 GiB. Those layers can be
shared by multiple containers, so this is not a separate 9.3 GiB per pod.

The larger registry total here includes PXE artifacts added after the payload
library image. Removing the intermediate builder would reduce this registry
from approximately 7.54 to 5.65 GiB. The earlier 2.70 GiB measurement applies to
the payload image's registry before those additional artifacts are published.
The builder has no blob overlap with containerd in this audit, so its removal
does not reclaim the separate 2.53 GiB of runtime overlap.

The audited image's MicroK8s containerd was v1.6.36, used overlayfs, and its
normalized configuration had `discard_unpacked_layers = false`. Containerd supports making
compressed layers eligible for garbage collection after successful unpacking;
see its [CRI configuration documentation](https://github.com/containerd/containerd/blob/release/1.7/docs/cri/config.md)
and the [installed version's pull implementation](https://github.com/containerd/containerd/blob/v1.6.36/pkg/cri/server/image_pull.go).
The experiment below validated this opportunity. The recipes now enable it as
described under "Containerd build integration". The rebuilt chain has the new
setting; original artifacts retain their original setting.

An implementation must cover the direct `ctr images pull` in
[`preload-core-image.sh`](../library/nico/control-plane/preload-core-image.sh)
as well as Kubernetes CRI pulls. Changing the CRI setting alone does not change
that direct pull path or prove existing blobs are collectible. Retain the
registry for DPU pulls and Helm charts, and retain unpacked runtime snapshots.
Validate garbage collection, reboot, pod recreation, local image pulls, and
registry startup before publishing a change. Applying it before the
control-plane library layer is captured is necessary to avoid shipping the
old bytes in an immutable parent layer.

The initial audit measured overlap without reclaiming it. The remaining
containerd content includes images from other registries;
the full 6.34 GiB must not be described as a duplicate of the embedded registry.
The audit booted the image for storage inspection, not a complete DPF stack
acceptance run. Runtime configuration was unchanged and the disposable VM was
removed. Audit data is under `build/nico-containerd-audit-20260911/`.

## Containerd discard experiment

A subsequent disposable AMD64 VM from the same final control-plane artifact
tested `discard_unpacked_layers = true` with MicroK8s containerd v1.6.36. The
experiment reclaimed **2,716,209,152 bytes (2.530 GiB)** of compressed content:

| Measurement | Before | After cleanup | After VM reboot |
| --- | ---: | ---: | ---: |
| Containerd content store | 6.348 GiB | 3.818 GiB | 3.818 GiB |
| Content overlapping the embedded registry | 2.531 GiB | 0.92 MiB | 0.92 MiB |
| Embedded registry | 7.537 GiB | 7.537 GiB | 7.537 GiB |

The baseline is a new boot, so its content allocation differs slightly from
the initial audit. Remaining overlap consists of metadata and shared blobs.
The experiment left the other registries' existing cached content in place.
The previously implemented PXE and builder-registry cleanups were not applied
to this VM; the containerd saving is separate from those changes.

Changing the configuration and restarting containerd reclaimed **zero bytes**
from existing images: their manifest labels still retained the compressed
layers. A freshly pulled 70.8 MiB BMC mock image did discard its layers
automatically after successful unpacking.

For the existing cache, the prototype validated the selected platform's
manifest/config digests, matching layer counts, committed overlayfs snapshot,
and the config's reference retaining that snapshot. It then removed only the
manifest labels retaining compressed layers, preserving the manifest-to-config
and config-to-snapshot references. Thirteen native image manifests were
validated. An explicit collection pass was necessary: creating an empty,
short-lived containerd lease and deleting that lease with `--sync` made
containerd collect unreferenced resources before measuring. No blob or snapshot
files were removed directly.

Validation included:

- Core's running probe continued executing both its API and admin CLI binaries.
- With the registry scaled to zero and its HTTP endpoint confirmed unreachable,
  new Core and BMC mock pods using `IfNotPresent` became ready in about one
  second. Their binaries executed from the retained unpacked snapshots.
- Repeated Core pod creation with `Always` became ready in 1.6–1.8 seconds.
  Registry access logs recorded digest resolution but no blob downloads.
- A full VM restart changed the guest boot ID. The enabled configuration and
  exact content-store savings persisted, and the registry recovered. Offline
  pod recreation passed again in about two seconds. Two further `Always`
  cycles took 1.2 and 1.8 seconds, each resolving the registry digest with zero
  blob GET requests.
- All 26 registry repositories retained identical tags, manifests, and blob
  descriptors, and registry allocation was unchanged.

The direct Core preload needs explicit integration. Running the repository's
unmodified `preload-core-image.sh` after cleanup restored **2.09 GiB** of
compressed layers and their retention labels, despite the CRI setting being
enabled. Releasing those references and collecting again returned the content
store to exactly 3.818 GiB. Repeating the cleanup released no further labels,
and Core still executed successfully.

These results support enabling the CRI setting before workload image pulls and
adding guarded collection after the direct Core preload. Both changes need to
run before capturing the relevant library layers. The experiment is retained
under `build/nico-containerd-discard-20260911/`, with summary data in
`results.json`. The subsequent recipe integration is described below.

The pod probes were bound to the disposable node with zero CPU/memory requests
because existing workloads reserved its available CPUs. They exercised image
availability and process startup, not a complete NICo/DPF acceptance workflow.
That experiment did not test ARM64, other containerd versions, a fresh library
build, or compressed image transfer sizes. Subsequent AMD64 build validation is
recorded above. The disposable VM and experiment sessions were removed after
validation.

## Containerd build integration

Both dependency architectures install
[`configure-containerd-storage.py`](../library/nico/deps/configure-containerd-storage.py)
and run it before enabling the workload addons. It changes only the CRI image
storage table in MicroK8s' containerd template, preserving its substitution
variables. A persistent restart marker makes a failed edit or restart retry on
the next boot; an unchanged, previously applied setting does not cause another
restart. Configuration versions 2 and 3 are covered by fixtures; the runtime
experiment used version 2 with containerd v1.6.36.

The control-plane preload now calls
[`cleanup-containerd-image.py`](../library/nico/deps/cleanup-containerd-image.py)
after a successful direct pull. The helper validates the selected platform's
content digests, complete committed overlayfs snapshot, and retention labels
before removing the manifest's compressed-layer references. It preserves the
config and snapshot references, then waits for containerd garbage collection
using an empty expiring lease. Other images' references remain under
containerd's normal shared-content ownership rules. A failed pull or failed
cleanup stops provisioning. Repeating cleanup also completes collection after
an interrupted earlier attempt.

This places the policy in `nico-deps` and Core collection in `nico-dpf`, before
those immutable layers are captured. The final lab inherits the setting for
its Kubernetes pulls. Rebuild in that order: dependency, payload, DPF control
plane, then final lab. Cleaning only the final lab cannot recover bytes already
stored in its parent layers.

The storage fixture suite and preload success/failure ordering checks pass:

```sh
PYTHONDONTWRITEBYTECODE=1 python3 library/nico/deps/tests/toolchain/test-containerd-storage.py
sh library/nico/control-plane/tests/microk8s/test-preload-core-image.sh
```

The dependency VM test also checks the rendered setting and completed restart.
It passed on the freshly rebuilt dependency image. The DPF rebuild completed
the direct Core preload and guarded cleanup successfully. The 2.530 GiB
experiment result is a guest-content measurement; rebuilt layer allocations
are recorded separately above, and OCI registry transfer savings remain
unmeasured.

## Remaining opportunities

Before registry cleanup, the embedded registry contained 4.58 GiB of unique
referenced compressed layers. Its two largest repositories were the shared
NICo runtime image (2.09 GiB) and `nico-buildcontainer` (1.89 GiB). Other locally
built service images range from about 18 MiB to 119 MiB; Keycloak is about
249 MiB. Repository sizes overlap where images share layers.

The pinned upstream Core Dockerfile enables release debug information and
copies multiple binaries into one runtime image. Reducing that payload would
also reduce the later control-plane layer's unpacked container content. Any
packaging change needs binary and service validation; adding a later layer that
overwrites large binaries would retain the original bytes in the image chain.
