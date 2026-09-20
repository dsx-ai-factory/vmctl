<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Example-owned OVS CNI image

Replaces only `/ovs` with the [linked Go adapter](../src/ovs-cni/linked.go),
calling unchanged shipped CNI handlers. Modeled SFs use `system` instead of
`dpdk`; modeled uplinks receive the [lab MTU allowance](../README.md#networking-and-limits).
Marker and mirror plugins remain byte-identical. The linked binary needs no
delegate; `NICO_OVS_CNI_UPSTREAM` affects only the diagnostic build.

Before a modeled SF is reassigned across bridges, the adapter uses live OVSDB
state to remove its obsolete port from the actual owning bridge. This runs
under the SF ownership lock and requires the endpoint to be back in the DPU
namespace; the native CNI owner check remains in force. Same-bridge handling
stays native. A delayed DEL uses its native ADD cache to check current SF
ownership and cannot reset a newer attachment. No bridge ownership file is
introduced, and physical devices retain their native handlers.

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

The [disposable CNI fixture](../cni-attachment/README.md) checks image
installation and lifecycle independently. Publication or isolated CHECK success
does not prove a Multus/DPF rollout; `verify-dpf.sh` checks all configured DPU nodes
and their selected CNI image, and tenant traffic remains a separate gate.
