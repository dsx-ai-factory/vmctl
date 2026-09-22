<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Example-owned OVS CNI image

Replaces only `/ovs` with the [linked Go adapter](../src/ovs-cni/linked.go),
calling unchanged shipped CNI handlers. Native SFs use `system` instead of
`dpdk`; uplinks receive the [lab MTU allowance](../README.md#networking-and-limits).
Marker and mirror plugins remain byte-identical. The linked binary needs no
delegate; `NICO_OVS_CNI_UPSTREAM` affects only the diagnostic build.

Native SF devices and representors are discovered through kernel sysfs. The
kernel owns their lifetime when a pod namespace disappears. No synthetic sysfs,
SF inventory file or namespace pin is needed. ADD, CHECK and DEL retain the
upstream handlers; the adapter selects software OVS ports and uplink MTU.

## Build

Use the pinned base in [Containerfile](Containerfile) and its unchanged
`/source-code.tar.gz`. [build-linked.sh](build-linked.sh) verifies that
archive's digest and restores only checksummed non-Go assets from
[assets.tsv](assets.tsv) in a private GOPATH. Archived Go source is not patched;
there is no direct/VCS download fallback.

Requires Linux AMD64/ARM64, Go 1.26.7, Bash, jq, ripgrep, archive utilities,
a C compiler for race tests, and Docker. From the repository root:

```sh
output=$(mktemp -d /tmp/nico-ovs-cni-image.XXXXXXXX)
bash examples/nico-local-dpf/cni-image/build-linked.sh /path/to/source-code.tar.gz "$output"
bash examples/nico-local-dpf/cni-image/build-image.sh "$output"
export NICO_LOCAL_OVS_CNI_ARTIFACTS="$output"
```

The scripts run Go/race tests, build linked and stock-control ARM64 binaries,
verify preserved upstream files, and save `cni-image.tar.gz`, `cni-image.ref`,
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

The [CNI diagnostic](../cni-attachment/README.md) checks a reserved native SF. Publication or isolated CHECK success
does not prove a Multus/DPF rollout; `verify-dpf.sh` checks all configured DPU nodes
and their selected CNI image, and tenant traffic remains a separate gate.
