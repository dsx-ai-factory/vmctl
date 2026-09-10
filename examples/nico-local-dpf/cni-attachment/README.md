<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Focused modeled-SF CNI validation

Status: **direct lifecycle and packaged-image installation passed in disposable
Spark VMs**, including unchanged upstream CHECK and a broken-port negative
control. A self-contained image is now built; it is not deployed to the retained
cluster. That DPU's CHECK still detects its unrelated broken ports, which were
not repaired or ignored. Real DPF/Multus integration remains a separate gate.
This is not NICo/HBN networking E2E success.

## Adapter boundary

[`src/ovs-cni`](../src/ovs-cni/main.go) changes `interface_type: dpdk` to
`system` for an existing modeled SF. Recognition requires the example's
bind-mounted auxiliary bus, matching SF number, and a real kernel veth
representor. It reads the exposed hardware filesystem, not another example
component's private inventory. It leaves device ID, bridge, IPAM, previous
results, unknown fields, environment and command arguments intact.

For modeled `p0_if`/`p1_if` uplinks only, current source also adds 50 bytes to
the effective requested MTU. The disposable fixture adds two uplink attachment
cycles with NAD MTU 9000 and DPF argument MTU 1500. It requires actual endpoint
and representor MTUs of 1550, native CHECK success, and bidirectional 1550-byte
DF packets. These new assertions have not yet been run on Spark; the historical
results below cover the earlier port-type-only adapter. The extra MTU slice
does not run against a retained SF. Real HBN/VXLAN acceptance remains separate.

The fast-loop binary delegates to the installed upstream executable selected
explicitly by `NICO_OVS_CNI_UPSTREAM`. It checks the delegate's SHA-256, rejects
recursion, preserves upstream stdout/stderr and exit status, and does not
replace `/opt/cni/bin/ovs`. Malformed requests and non-modeled devices are left
for upstream validation. The adapter does not allocate devices, create a
replacement interface, install tenant routes, claim hardware offload, suppress
CHECK errors, or edit Kubernetes network definitions.

Pinned provenance inspected on September 9 PDT / September 10 UTC, 2026:

- Image: `nvcr.io/nvidia/doca/ovs-cni-plugin:v26.4.0`
- Image manifest: `sha256:162caeb599709a48bd847beadd9ea158b657158b64a7313ef9d9ea8862ead41e`
- `/ovs` SHA-256: `f6a3bb212ff263a0ce7e0b40f190a6767d8c70707c6c814812271fdaa994b455`
- Image `/.version`: `v26.4.0-rc.5.2+50fab50af0bfa6-dirty`
- Image `/source-code.tar.gz` SHA-256: `eaa6af2f4c69ca09a27561252ddc55c5f0c3d42d18002967e22f76ae94f42097`

The archive contains vendor-modified OVS-CNI Go sources and vendored dependency
Go sources, not an interchangeable checkout of today's public upstream main.
It lacks module metadata and non-Go assets such as protobuf's embedded
`editions_defaults.binpb`. A source-linked packaging experiment failed on those
missing assets and GOPATH vendor resolution. That incomplete build recipe and
entrypoint were removed; no patched upstream source or replacement dependency
set was introduced. The follow-up [image build](../cni-image/README.md) now
restores explicitly checksummed non-Go inputs at their recorded versions and
links the unchanged handlers into the adapter. It uses a scoped common vendor
parent, avoiding the earlier GOPATH-root vendor-resolution failure. The stock
chart still copies only its normal three plugins; no delegate is added.

## Local regressions

```sh
bash examples/nico-local-dpf/tests/cni-attachment/test.sh
```

These test Go translation, hardware recognition, large/unknown JSON values,
delegate integrity, failure propagation, reservation-pod cleanup, disposable
VM collision/partial-launch/cleanup handling, and disposable ownership using a
fake `vm` function. They do not contact Spark or create network interfaces.
The translation regression was observed failing with translation disabled,
then passing with the implementation, including `go test -race`.

## Disposable clean-CHECK loop

`disposable.sh` uses one private-network ARM64 VM from the cached
`library/ubuntu-26.04-arm64:latest` image, through the matching installed `vm`.
It does not rebuild images, launch a second NICo stack, join the DPU cluster,
or run HBN/NVUE. This is direct CNI validation, not Multus reconciliation or
host-to-host E2E. Check for earlier active tests before starting it.

Prepare a payload directory containing ARM64 executables named `ovs` (the
adapter), `hardware-init`, and `mlnx-sf`, built from this example with
`CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -buildvcs=false -trimpath`.
Also supply the unchanged, pinned upstream `/ovs` as `ovs-upstream`, the
installed `/opt/cni/bin/static` as `static`, and a copy of this example's
`dpu/install-doca-openvswitch.sh`. The runner intentionally takes explicit
artifacts and does not fetch source, access registries with credentials, or
perform Git operations. The static plugin SHA-256 is
`895ef6c5457b5061f4f8c7cb5549062d18ffef01a20d7ea312352e55f4673453`.

On Spark, with this directory and the payload transferred:

```sh
bash examples/nico-local-dpf/cni-attachment/disposable.sh /absolute/path/to/payload
```

The guest installs the same pinned DOCA OVS packages as the DPU image. The
existing `hardware-init` and `mlnx-sf` binaries create a complete modeled bus
and one SF backed by a real veth pair and RXE device. Its representor remains
in the VM's root namespace. Only the CNI moves the SF endpoint. A dedicated
whole-VM ownership guard checks the machine identity and work directory;
there is no fabricated kubelet checkpoint or allocation pod.
The SF preflight permits kernel IPv6 link-local addressing but rejects
configured IPv4 and global IPv6 addresses. It saves the original link/address
state before attempting attachment.

The same lifecycle/packet test runs against the real upstream binary. In
addition, it deliberately changes only the owned port back to unusable DPDK,
requires CHECK to fail, restores `system`, and requires CHECK to pass again.
The retained-DPU runner never performs this fault injection.

The runner refuses name collisions, cleans partial launches and failures,
retrieves guest results before teardown, and prints its Spark artifact
directory. `guest.log`, `results.tar`, and the resolved `vm.yaml` remain there
after the disposable VM and network are removed. Cleanup failures remain
terminal and print the exact retry command. No retained-stack VM is targeted.

## Retained Spark loop

First verify that no earlier test is still running and that the installed
`vm` matches its daemon. This runner targets the existing `nico-local-dpf-nico`
and `nico-local-dpf-dpu-1` machines, and their known DPU Kubernetes node name.
It does not launch, restart, or rebuild any VM.

Build an ARM64 adapter from the repository root, transfer it and this directory
to Spark, and run there with the matching installed `vm` in PATH:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -buildvcs=false -trimpath \
  -o /tmp/nico-ovs-cni-arm64 ./examples/nico-local-dpf/src/ovs-cni
bash examples/nico-local-dpf/cni-attachment/run.sh /tmp/nico-ovs-cni-arm64
```

The runner creates a temporary resource-only pod requesting one
`nvidia.com/bf_sf`. The real device plugin reserves the SF atomically; the pod
uses host networking and has no Multus attachment. The guest checks ownership
against kubelet's checkpoint before touching the SF. It refuses an already
attached representor. It creates only a uniquely named OVS bridge and network
namespace, using `198.18.254.0/30` after a collision check. A file lock and a
reservation-label check reject overlapping runs.

It compares stock ADD with adapted ADD on the same reserved SF, using fresh
container IDs and normal DEL between cycles. It checks interface identity,
real OpenFlow port state, bidirectional packets, CHECK, repeated DEL,
reattachment and missing-device failure. If CHECK fails, the diagnostic remains
visible, the remaining independent packet/DEL checks run, and the overall test
still exits unsuccessfully. This is not a pass override.

Cleanup returns the SF before deleting its namespace. If recovery cannot be
verified, the runner retains the reservation pod rather than allowing that
device to be allocated elsewhere. Do not delete a namespace containing a
reserved SF: that can destroy both ends of the modeled veth pair. Artifacts are
retained in the printed Spark and DPU temporary directories.

## Observed results and failed attempts

Durable session logs on the development workstation are under
`~/.local/state/codex-tmux/`, named `vmctl1-cni-attachment-N.log`.

| Run | Result |
| --- | --- |
| 1 | Test fixture omitted `unix:` in the OVSDB URL; stock rejected the request before attachment. Corrected the fixture. Cleanup completed. |
| 2 | Stock correctly failed its link-state readiness check and rolled back its unusable DPDK port. Corrected the test's assumption that a broken port would remain after ADD. Cleanup completed. |
| 3 | Adapted ADD created `pf0sf26` as `system`, OpenFlow port 37936, with no port error. CHECK failed on 29 unrelated OVS interfaces. Cleanup completed. |
| 4 | An attempted separate OVS process/database/network namespace invalidated the modeled representor's sysfs visibility and removed its RXE device. The guard retained the reservation. Returned both SF ends, restored the representor bind mount and `rxe26` through the existing `mlnx-sf` owner, stopped the test OVS daemons and removed their namespaces, then deleted the reservation. Removed this unsuitable fixture from the repo. |
| 5 | Stock negative control passed. Adapted ADD, both directions of ping (zero loss), DEL, repeated DEL, a second ADD/traffic/DEL cycle, and missing-device rejection passed. Both CHECK calls failed on the same 29 unrelated interfaces; overall exit was 1. Cleanup completed. |

Run 5 artifacts: Spark `/tmp/nico-cni-attachment.fpriecKE`; DPU
`/tmp/nico-cni-attachment.fSuZmDYi`. Run 4's abandoned test-only CNI cache entry
was moved out of the active cache into its artifact directory as
`/tmp/nico-cni-attachment.4PLxfLrT/abandoned-cni-cache.json`; it is recoverable.

Additional observations: `kubectl exec` failed with `Unauthorized` even though
API reads worked; no credential repair was attempted. Used the authorized VM
shell instead. The old `vmctl1-dpf-reconcile-2` run had already exited with a
DHCP-network-configuration timeout before these tests began.

All test reservation pods were deleted. The installed CNI checksum is unchanged.
No HBN-owned interfaces or production OVS ports were converted, no existing
workload or daemon was restarted, and no NICo/DPF/core/builder source changes were made. An
on-disk kubelet device checkpoint can retain the last deleted reservation UID;
it is not by itself proof of a running pod. Do not edit kubelet's checkpoint to
make a cleanup assertion pass.

### Disposable follow-up — September 9 PDT / September 10 UTC, 2026

The user authorized a complete disposable DPU fixture without changing the
retained stack. Two runs were supervised sequentially; the first VM/network
were confirmed removed before the retry started. Neither run rebuilt images.

- `vmctl1-cni-disposable-1`: stopped during SF preflight, before ADD. The
  original link snapshot showed the freshly created SF UP, but the fixture
  did not yet capture addresses. Investigation identified the overly strict
  zero-address guard; its rejection of an IPv6-link-local-only interface was
  reproduced locally. Fixed it to permit only IPv6 link-local addresses and
  added regression cases retaining rejection of IPv4/global IPv6. The old
  predicate was observed failing the new positive case. Added address-state
  capture and an explicit rejection diagnostic. Artifacts:
  `/tmp/nico-cni-disposable.liME1b07` on Spark. Exit 1; VM/network removed.
- `vmctl1-cni-disposable-2`: **passed, exit 0**. The recorded fresh SF had a
  kernel-generated, link-scoped `fe80::/64` address, confirming the fixture
  needs to handle this normal state. `mlx5_core.sf.0`/`pf0sf0`, OpenFlow port
  41728, `type=system`, `error=[]`. Stock DPDK ADD failed and rolled back as
  expected. Adapted ADD/CHECK, bidirectional ping (zero loss), DEL, repeated
  DEL, and a second ADD/CHECK/traffic/DEL cycle passed. CHECK on the deliberately
  broken owned port returned code 999 naming `[pf0sf0]`; after restoring
  `system`, CHECK passed again. Missing-device ADD remained an upstream failure.
  Artifacts: `/tmp/nico-cni-disposable.NajwDtLS` on Spark, including
  `results.tar` and `guest.log`. VM/network removed.

The fixture used DOCA OVS package `3.4.0040-1.2604086`, OVS `3.4.0040`
(`26.04-based-3.3.6`), and iproute2 `6.19.0-1ubuntu1.1`, matching the inspected
retained DPU packages. The pinned upstream CNI checksum remained unchanged.
Only existing example hardware-model binaries were built; no upstream CNI,
NICo, DPF, vmctl core, or builder source was changed. No Git operation occurred.

Final inspection found exactly the original 13 running lab VMs, no disposable
CNI network/VM, and no active test process. Durable workstation logs are
`~/.local/state/codex-tmux/vmctl1-cni-disposable-{1,2}.log`; local regression
and ARM64 build output is in `vmctl1-cni-disposable-build.log` there.

The next follow-up cleared self-contained image packaging and isolated node
installation; see below. Real Multus/DPF reconciliation and host-to-host E2E
remain unvalidated. The
earlier namespace-isolation failure remains a useful constraint: do not move a
retained representor out of its hardware-model namespace to isolate OVS CHECK.

### Packaged-image follow-up — September 9 PDT / September 10 UTC, 2026

`vmctl1-cni-packaged-1` passed with exit 0. Its owned VM loaded the example
image and ran the stock chart's three-plugin copy command. Installed hashes
matched the image. VERSION matched both the shipped upstream binary and an
unchanged source rebuild. The full lifecycle then used the installed
`/opt/cni/bin/ovs`, not a separately transferred test executable, with
`NICO_OVS_CNI_UPSTREAM=/must-not-be-used-by-linked-cni`.

Stock ADD failed/rolled back as expected. Linked ADD/CHECK/traffic/DEL,
reattachment and repeated DEL passed; all four ping checks had zero loss.
Broken-port CHECK returned code 999 naming `[pf0sf0]`; CHECK passed again after
restoration. Missing-device ADD remained an upstream error. The SF was returned
and the VM/network removed. Final inspection found only the original 13 running
lab VMs and no active test. No retained stack or registry was updated.

Artifacts: Spark `/tmp/nico-cni-disposable.bJSijTJo`; workstation build
`/tmp/vmctl1-cni-image.elsUesdj`; durable log
`~/.local/state/codex-tmux/vmctl1-cni-packaged-1.log`.
Image: `localhost/nico-local-ovs-cni:606f0e671f94ee41`.
Manifest: `sha256:50a15c7f27c40bc9b1489c44f6939d815551aeeb67dee6c2156e01ccb7418014`.
Installed binary: `606f0e671f94ee41bc438fd36411521ccd3f24fe26f0f2fb975647495afea17f`.

Packaging investigation also found missing assembly in the Go-only vendor
archive: the first unchanged-source build failed with missing syscall function
bodies. Restoring checksum-pinned assembly and protobuf data at the binary's
recorded dependency versions fixed the build without changing any archived Go
file. The first build log is `vmctl1-cni-stock-source.log`; its successful retry
is `vmctl1-cni-stock-source-2.log`.

Before the VM's image comparison, corrected its metadata to use the archive's
verified config digest (`sha256:b956ad53b0d8415792008cbf4f478f0b7268c3d37758a0917317dc0f16c30332`).
Docker's containerd-backed store reports the manifest ID, whereas Podman uses
the config ID. The harness now derives and verifies the config digest directly
from the archive; regressions cover OCI/classic archive paths and tampered
config bytes. No image rebuild or test restart was needed for that correction.
