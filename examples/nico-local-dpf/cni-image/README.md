<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Example-owned OVS CNI image

Replaces only `/ovs` with the [linked Go adapter](../src/ovs-cni/linked.go),
calling the shipped CNI handlers with the [ownership cleanup patch](patches/0001-owned-port-cleanup.patch). In software mode, mlx5 SFs use
`system` instead of `dpdk`; uplinks receive the [lab MTU allowance](../README.md#networking-and-limits).
Marker and mirror plugins remain byte-identical. The linked binary needs no
delegate; `NICO_OVS_CNI_UPSTREAM` affects only the diagnostic build.

When `/etc/nico-local-doca-on` is a regular file, ADD, CHECK and DEL call
upstream handlers directly with the original argument object and stdin bytes.
The adapter skips device probing, namespace preparation, DPDK-to-system
translation and MTU adjustment. Missing marker retains software behavior;
unreadable or non-regular markers fail with a structured error.

In software mode, native SF recognition checks the auxiliary driver, PCI parent, and an SF
representor on that same parent. It reads `sfnum` rather than assuming the
auxiliary device index is the SF number. Native SFs retain upstream namespace
and cleanup handling; the adapter does not create namespace pins.
This covers CNI's direct OVSDB writes as well as the separate SFC socket adapter.

In software mode, before a native SF is reassigned across bridges, the adapter uses live OVSDB
state to remove its obsolete port from the actual owning bridge. This runs
before upstream ADD moves the endpoint and requires the endpoint to be back
in the DPU namespace; the upstream CNI owner check remains in force. Same-bridge
handling and DEL use the upstream handlers and their ADD cache. No bridge
ownership file is introduced.

## Build

Use the pinned base in [Containerfile](Containerfile) and its unchanged
`/source-code.tar.gz`. [build-linked.sh](build-linked.sh) verifies that
archive's digest and restores only checksummed non-Go assets from
[assets.tsv](assets.tsv) in a private GOPATH. After verifying the archive, the script builds the unchanged stock control
binary, then applies the tracked cleanup patch with zero fuzz. Patched source,
regressions, patch, and before/after Go-file manifests ship in the source bundle.
There is no direct/VCS download fallback.

The patch deletes only a captured Port UUID after an atomic name/ownership
snapshot check, detaching its actual Bridge references in the same transaction.
Native DPDK ADD retries require matching pod UID, netns and interface; foreign
rows fail closed. Failed ADD rolls back only UUIDs created by that operation.
Legacy DEL retains its upstream generic-owner policy. Separate stale-helper
`ovs-vsctl -t 7` timeouts and lost insert replies are not solved by this patch;
it does not establish that an old pod is dead or authorize adopting its port.

Requires Linux AMD64/ARM64, Go 1.26.7, Bash, jq, ripgrep, archive utilities,
a C compiler for race tests, GNU patch, and Docker for image packaging. From the repository root:

```sh
output=$(mktemp -d /tmp/nico-ovs-cni-image.XXXXXXXX)
bash examples/nico-local-dpf/cni-image/build-linked.sh /path/to/source-code.tar.gz "$output"
bash examples/nico-local-dpf/cni-image/build-image.sh "$output"
export NICO_LOCAL_OVS_CNI_ARTIFACTS="$output"
```

The scripts run adapter and cleanup Go/race tests, build linked and unchanged
stock-control ARM64 binaries, verify source manifests, and save `cni-image.tar.gz`, `cni-image.ref`,
`cni-image.id` and `image-files.sha256`. Source/checksums ship inside the image.
The image stays local; building does not push it.

## Deploy and validate

Fresh lab builds consume `NICO_LOCAL_OVS_CNI_ARTIFACTS`, publish to the lab
registry and select the immutable image through
`DPFOperatorConfig.spec.ovsCNI.cni.image`. First boot restores that selection
before discovery. See the [main workflow](../README.md#images-and-configuration).

For a retained lab only, run the following on the VM host between tests:

```sh
bash examples/nico-local-dpf/install-ovs-cni.sh "$output"
export NICO_LOCAL_OVS_CNI_IMAGE=$(cat "$output/cni-cluster.ref")
```

The [CNI checks](../cni-attachment/README.md) cover local regressions and
reserved-device diagnostics. Publication or isolated CHECK success
does not prove a Multus/DPF rollout; `verify-dpf.sh` checks all configured DPU nodes
and their selected CNI image, and tenant traffic remains a separate gate.

## Cleanup regression evidence and limits

The patch includes an optional private OVSDB integration test. Set
`CNI_CLEANUP_OVS_ROOT` to an extracted Open vSwitch package tree containing
`usr/bin/ovsdb-tool`, `usr/bin/ovs-vsctl`, `usr/bin/ovs-appctl`,
`usr/sbin/ovsdb-server` and `usr/share/openvswitch/vswitch.ovsschema` before
running `build-linked.sh`. It starts only a temporary userspace database,
never ovs-vswitchd or a deployed socket, and removes it on completion.
Set `LD_LIBRARY_PATH` to the extracted library directory if the tools need
non-system shared libraries. Without those tools that test explicitly skips; transaction unit tests still run.

The reviewed candidate reproduced the cross-bridge referential-integrity failure
before the fix and passed against private OVS 3.3.9 afterward. Regressions cover
Interface garbage collection, main/patch rollback, foreign ownership, UUID
replacement races and timeout-after-commit verification. This source integration
has not itself been deployed. The pinned upstream plugin test package has an
existing compile error referencing missing `EnvArgs.MTU`; the build does not
hide or edit that mismatch. Adapter tests compile and exercise the production
plugin, while cleanup tests run separately. These checks are not a complete
Multus lifecycle or concurrent controller rollout test.

## Stock CNI for the Spark DOCA profile

Use `bash examples/nico-local-dpf/cni-image/export-stock.sh OUTPUT_DIRECTORY`
with an empty existing directory. This pulls the pinned ARM64 vendor image,
exports it without building or replacing any binary, and produces the same
artifact layout consumed by `prepare.sh` and `publish.sh`. Set
`NICO_LOCAL_PROFILE=spark` and use these artifacts for the native profile.
The publisher verifies the archive config digest before selecting the mirrored
image. The linked adapter above remains available for software forwarding.
