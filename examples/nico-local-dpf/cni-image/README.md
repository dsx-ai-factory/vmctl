<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Example-owned OVS CNI image

Status: built and passed isolated installation/lifecycle validation on Spark
on September 9, 2026. Image `localhost/nico-local-ovs-cni:606f0e671f94ee41`.
Not pushed or deployed to the retained DPU cluster. See the
[full test record](../cni-attachment/README.md#packaged-image-follow-up--september-9-pdt--september-10-utc-2026).

This image replaces only `/ovs` with the Go hardware-boundary adapter from
[`src/ovs-cni`](../src/ovs-cni/linked.go). The adapter translates an existing
modeled SF's `interface_type: dpdk` to `system`, then calls the **unchanged
shipped CNI handlers** through their original CNI skeleton. No delegate binary,
runtime unpacking, extra node service, chart patch, or readiness override is
needed. The upstream marker and both mirror plugins remain byte-identical.

The current source also adds 50-byte headroom to the effective requested MTU
only for modeled `p0_if`/`p1_if` uplinks. It preserves DPF argument precedence,
leaves tenant interfaces and real devices untouched, and uses the same
translation for ADD/CHECK. This approved IPv4 VXLAN lab accommodation requires
a new image; the historical image/test results above do not validate it.
No archived upstream Go source is modified.

The linked build is distinct from the default external-delegate diagnostic
build. `NICO_OVS_CNI_UPSTREAM` has no effect on the linked executable.

## Build inputs

The base image is pinned to
`nvcr.io/nvidia/doca/ovs-cni-plugin@sha256:162caeb599709a48bd847beadd9ea158b657158b64a7313ef9d9ea8862ead41e`.
Obtain its `/source-code.tar.gz` without substituting a newer upstream checkout.
The build requires SHA-256
`eaa6af2f4c69ca09a27561252ddc55c5f0c3d42d18002967e22f76ae94f42097`.

That vendor archive contains Go sources but omits non-Go build inputs and
module metadata. The build uses a private, scoped GOPATH workspace rather than
rewriting its dependency graph or this repository's module files. It restores
four explicitly checksummed inputs listed in `assets.tsv`: protobuf's embedded
edition defaults, Linux ARM64/AMD64 syscall assembly, and AMD64 xxhash assembly.
Their module versions come from the original executable's build metadata:
protobuf v1.36.7, x/sys v0.45.0, and xxhash/v2 v2.1.2. Downloads use the public
Go proxy with no direct/VCS fallback. All archived Go files are hash-checked
before and after the build; none is patched or replaced.

Use the repository's Go 1.26.7 toolchain on Linux AMD64 or ARM64, with Bash,
jq, ripgrep, standard archive/core utilities, a C compiler for race tests, and
Docker for image assembly:

```sh
output=$(mktemp -d /tmp/nico-ovs-cni-image.XXXXXXXX)
bash examples/nico-local-dpf/cni-image/build-linked.sh /path/to/source-code.tar.gz "$output"
bash examples/nico-local-dpf/cni-image/build-image.sh "$output"
```

The first script runs native Go/race tests and builds ARM64 linked and unchanged
stock-control binaries. The second builds a local image tagged by the linked
binary checksum, verifies the preserved upstream files, and saves
`cni-image.tar.gz`, `cni-image.ref`, `cni-image.id`, and `image-files.sha256`.
The ID is the verified archive configuration digest, not an engine-specific
image display ID (Docker's containerd store can report the manifest digest).
It uses an empty Docker credential configuration, disables Git metadata
collection, never starts its temporary inspection containers, and removes
them afterward. It does not push the image. Source inputs and checksums ship
inside the image as `/nico-ovs-cni-source.tar.gz` and `/nico-ovs-cni-SHA256SUMS`.
The original `/source-code.tar.gz` remains unchanged.

## Isolated installation test

Use the existing [disposable CNI fixture](../cni-attachment/README.md). Its
payload additionally contains the four `cni-image.*`/checksum files above and
`ovs-stock-rebuilt`. The ordinary `ovs` payload must be the linked binary from
the same build. Supply the usual hardware-init/mlnx-sf binaries, pinned original
`ovs-upstream` and static IPAM executable, and the DPU DOCA-package installer.

The fixture loads the image inside its owned VM, checks the image ID, and runs
the [DPF v26.4.0 chart's unchanged three-plugin copy command](https://github.com/NVIDIA/doca-platform/blob/v26.4.0/deploy/charts/dpu-networking/charts/ovs-cni/values.yaml).
It checks installed hashes and VERSION compatibility with both the shipped and
rebuilt stock binaries. It then exercises the actual installed `/opt/cni/bin/ovs`
through ADD/CHECK/traffic/DEL, repeats attachment, injects an owned-port fault,
and checks missing-device rejection. A deliberately invalid delegate path
proves the installed binary does not depend on the diagnostic helper.

No retained-stack VM is modified, no image parent is rebuilt, and no Kubernetes
allocation or reconciliation is simulated. This test is the packaging and
node-installation gate, **not a real Multus/DPF rollout**.

## Integration boundary

The rollout setting is
`DPFOperatorConfig.spec.ovsCNI.cni.image`, as defined by the
[pinned DPF API](https://github.com/NVIDIA/doca-platform/blob/v26.4.0/api/operator/v1alpha1/componentconfig_types.go).
Use an immutable image reference reachable by the DPU cluster and update the
example's owning configuration, not an Argo-managed child DaemonSet.

For a retained control plane only, run
`bash examples/nico-local-dpf/install-ovs-cni.sh "$output"` on the VM host.
It transfers the validated archive, publishes it only to the control plane's
local registry, verifies the registry manifest's config digest, and records
the cluster-reachable immutable reference in `$output/cni-cluster.ref`.
`configure-ovs-cni.sh` selects that reference through the unique
DPFOperatorConfig, preserving other settings and removing only the deprecated
image field if present. No registry credentials or upstream push is involved.

For the complete owner journey, set `NICO_LOCAL_OVS_CNI_ARTIFACTS` to this build
directory before `prepare.sh` or `run.sh`. The control-plane image build
publishes the archive and records its immutable reference at
`/usr/share/nico-local/ovs-cni/cni-cluster.ref`. Image-owned first boot restores
the DPFOperatorConfig selection after topology setup, before discovery. It
does not republish the archive or call an external installer at launch.
When running provisioning or verification separately, export
`NICO_LOCAL_OVS_CNI_IMAGE` from that image-built reference. Publication/selection is not
proof of installation: `verify-dpf.sh` separately requires three unique OOB
node addresses and a fully updated, Ready CNI DaemonSet on all three DPUs.
The real integration test remains pending until those checks and actual
Multus/tenant traffic pass. No default external registry image is assumed.

The retained DPU's pre-existing OVS interface errors still make upstream CHECK
fail. This image does not suppress or repair them. Packaging validation must
not be reported as host-to-host networking or full NICo E2E success.
