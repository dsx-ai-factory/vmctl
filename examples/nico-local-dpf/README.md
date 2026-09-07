<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo, DPF, DPU, and BMC local acceptance lab

This example builds and runs a self-contained NICo development lab with one
control-plane VM and three modeled systems. Each system contains an
architecture-native host, an arm64 DPU, a host BMC, and a DPU BMC, for 13 VMs
in total. The tenant hosts are aarch64 on arm64 lab hosts and x86_64 on amd64
lab hosts. Private host/DPU links prevent a host from bypassing its paired DPU.
One runtime stack file, [`vm.yaml`](vm.yaml), declares the control plane and all
twelve target machines.

The example is an end-to-end behavioral test of NICo orchestration, DPF DPU
registration and service scheduling, Redfish power control, and control-plane
restart portability. It is not a claim that generic QEMU reproduces BlueField
firmware, PCIe, DMA, offload performance, or physical hardware sanitization.

## Self-contained build

The host supplies the repository-built `vm` CLI and its ordinary hypervisor
dependencies. It does not supply a NICo checkout, Helm, kubectl, Docker,
MicroK8s, a container registry, or prebuilt NICo payloads.

The expensive work belongs to the grouped NICo image chain under
`library/nico/`. Provisioning mode is part of the parent image identity, not a
build or runtime switch: `library/nico-dpf-<architecture>` includes DPF, while
`library/nico-pxe-<architecture>` is the explicit `--skip-dpf` sibling used by
the original [`nico-local`](../nico-local) example. Each image records its
fixed mode in `/usr/share/nico/provisioning-mode`.

1. `deps/` and `deps-arm64/` build `library/nico-deps-amd64` or
   `library/nico-deps-arm64` and initialize MicroK8s, its embedded registry,
   and the guest-local build and deployment tooling.
2. `images/` and `images-arm64/` build the matching
   `library/nico-images-<architecture>` image, fetch the selected NICo tag or
   commit inside its build VM, and build native Core and REST images plus the
   ARM64 NICo and DPF service images. It also publishes the four NICo DPU
   service charts to the embedded OCI registry. The image records the requested
   version and resolved source commit.
3. `control-plane/` and `control-plane-dpf-arm64/` build
   `library/nico-dpf-amd64` or `library/nico-dpf-arm64` and deploy those
   retained images, DPF v26.4, Kamaji, and the DPF prerequisites at build time
   with one Vault instance and one PostgreSQL instance.
4. `lab/` builds the local `nico-local-dpf/control-plane` tag. This is the first
   layer containing example-owned control-plane payloads: the patched
   `bmc-mock` image, lab integration, and architecture-selected host PXE
   tooling.
   It does not contain the site-specific DPU disk or its CA, and it does not
   clone, build, or deploy upstream NICo.

The first three images are catalog-owned reusable artifacts. The sibling
`library/nico-pxe-<architecture>` image family is catalog-owned as well and
shares the matching payload parent. On `main`, the
library acceptance workflow resolves or publishes each one under its immutable
`inputs-<input-hash>` tag and runs its focused acceptance test. The `lab/` recipe
is deliberately outside a literal `build/` directory, so catalog discovery
does not publish it; this example builds it explicitly from the native
`library/nico-dpf-<architecture>` image.

Including the Ubuntu root, each `library/nico-dpf-<architecture>` has four qcow
layers and `nico-local-dpf/control-plane` has five. OCI registry chunking is
separate from that qcow backing chain and may create a different number of
blobs.

The ARM DPU image provides the OS bytes that a physical BFB would install.
DPF still generates the per-DPU `bf.cfg`, sends it through Redfish
`UpdateService.SimpleUpdate`, and owns DPU-agent bootstrap and Kubernetes
enrollment. There is no DPU image export, host temporary VMI, or second
control-plane image build. All package, source, chart, and container work
remains inside a guest image build.

## Runtime portability

During construction the final library layers record certificate
fingerprints and transient build addresses. On the first runtime boot it
uses the example's cloud-init environment to create its final internal bridges,
refreshes the staged MicroK8s certificates once, and verifies that neither
build-time nor runtime IP addresses leaked into the serving certificate.
Ordinary restarts reuse that refreshed identity.

MicroK8s restarts the deployed pods after a VM start. The image-owned Vault is
unsealed after MicroK8s recovers; NICo, DPF, Kamaji, and the tenant-cluster DPU
services must then recover without redeployment from the host.

## Production components and modeled hardware

The lab runs NVIDIA's public `bmc-mock`, the real DPF operator and controllers,
Kamaji, architecture-native host boot artifacts, and the ARM64 NICo DPU
services. NICo creates the real
`DPUDevice`, `DPU`, `DPUDeployment`, and `DPUService` objects. DPF labels and
owns the tenant-cluster nodes and schedules the services. The example uses
public NICo and DPF APIs and does not write either system's storage directly.

`bmc-mock` is built from the exact public `infra-controller` commit pinned by
[`library/bmc/bmc-mock`](../../library/bmc/bmc-mock). A readable downstream
patch makes its existing DPU firmware fields configurable and forwards initial
and updated Redfish `BootOrder` state through its bounded libvirt adapter. In
this lab that adapter can act only on the stack-declared power target and maps
network-first order to the daemon's pending one-shot network boot. This is
enough for NICo's discovery transition without giving a guest persistent or
arbitrary VM control. The BMC image defaults model BlueField BMC, UEFI, CEC,
and NIC firmware versions and can be overridden through the corresponding
Packer variables.

Generic QEMU does not emulate BlueField PFs, VFs, representors, firmware VPD,
HBN, or an accelerated dataplane. DPF's unmodified `SimpleUpdate` reaches the
modeled DPU BMC. Its firmware adapter fetches the existing generated `bf.cfg`
from DPF's BFB endpoint, extracts only the two supported cloud-init files,
constructs a checksummed FAT removable medium, inserts it into that BMC's
stack-bound `power_target`, restores installed-OS boot selection, and restarts
only that DPU. The DPU consumes the read-only `NICO_DPF` medium before
`cloud-init-local`; it exposes no provisioning listener. This supplies the
NoCloud seed metadata that a real installed DPU image provides and, after
provisioning only, prevents the VM's original `CIDATA` disk from overriding
DPF's user-data. The control-plane compatibility proxy only forwards the
Redfish request and never downloads, rewrites, serves, or injects the payload.
The NVIDIA DPU agent then authenticates to DPF, retrieves
DPF's kubeadm secret, and enrolls the node itself; the host never enters a DPU
guest or creates a join command.

The example builds that agent from the integrity-checked v26.4 source tag with
a narrow `--skip-nvconfig` downstream patch. The QEMU service adds only the
documented hardware skip flags plus that version-pinned flag, because generic
virtio hardware has no BlueField devlink ports. Kubernetes configuration and
startup remain enabled, so the patch cannot bypass DPF's enrollment ownership.

The reusable [`library/dpu`](../../library/dpu) image installs
`nico-hardware-shim` and the minimum `flint` compatibility binary. The DPF
DPU-agent chart mounts that host `flint` binary, while the active site CA is
mirrored into the tenant cluster and mounted into the agent init container.
The NVUE shim is started on every DPU, but the DPF-generated agent currently
targets the DOCA HBN service rather than the host shim. Consequently, this
prototype verifies DPF provisioning and NICo service scheduling, not HBN/SF
readiness or the VPC dataplane. Wiring the DPF HBN/NVUE endpoint to the existing
shim is the remaining hardware-emulation boundary.

Each host still PXE-boots NICo's architecture-matched Scout bundle for
inventory.
Generic QEMU intentionally reports the hardware it actually exposes; the
example does not synthesize production GPU, TPM, disk, or PCIe inventory.

The host image is a small example-owned child of the native
`library/ubuntu-26.04-amd64` or `library/ubuntu-26.04-arm64` root.
It assigns 8 GiB of memory because Scout downloads its roughly 1.5 GiB root
filesystem into `/run`, whose default tmpfs limit is 20 percent of guest RAM,
before mounting it for discovery.
Its first-boot script configures the fixed admin fallback and private host-link
addresses retained for later dataplane coverage. Host discovery runs from NICo's
ephemeral PXE image, so the installed host image contains no external lifecycle
adapter or synthetic host-discovery service. The first disk boot also stages
the admin NIC's UEFI HTTPv4 entry in `BootNext` without rebooting. NICo's DHCP
service supplies its architecture-matched PXE URL to that HTTP client. NICo
consumes the one-shot entry when it restarts the host after the paired DPU
becomes ready; the next reboot returns to the installed disk.

A hard QEMU power cycle does not retain the `BootNext` value held by the
monolithic read-only OVMF or AAVMF image. In that case the daemon's indexed
one-shot network boot enters the firmware's PXE entry. The example relay
recognizes only the three declared host admin MACs and supplies the
architecture-matched bootstrap over TFTP, which returns the host to NICo's
normal Scout boot flow. No option ROM or NICo payload is embedded in the host
image.

OVMF and AAVMF native HTTP clients may omit DHCP vendor-class or architecture
options, although NICo uses both to choose its HTTP-boot response. The
example-local DHCP relay supplies the host-architecture-matched UEFI HTTP
identity only for the three known host admin MACs when a request has the
firmware root-path shape, has no hostname, and has no identity of its own. A
later installed-OS discovery clears the cached firmware identity, so this
compatibility rule cannot leak into ordinary host DHCP.

The repository-built `vm daemon` owns local QEMU lifecycle. Each BMC may act
only on its stack-declared `power_target`; the daemon derives that target from
the calling guest's kernel-reported vsock CID. A BMC never receives a state
path, QMP socket, arbitrary machine selector, or general daemon API.

## Networks

The control-plane VM connects directly to the same managed `vm` networks as
the other guests. Multus gives selected NICo pods secondary interfaces on the
guest-local `nico-vm-admin` and `nico-vm-fabric` bridges. DHCP, PXE, BMC, API,
and fabric traffic therefore reaches the modeled systems at L2; no host network
export is required. The PXE pod serves its normal API and artifacts on port
8080 and a second copy of the same source-built service on port 80 for the
portless boot URL embedded in NICo's architecture-matched iPXE binary.

| Plane | CIDR | Reserved addresses |
|---|---|---|
| Admin | `192.168.49.0/24` | relay `.1`, DHCP/internal MetalLB `.200`-`.220`, external MetalLB `.221`-`.230`, PXE TFTP `.231`, control-plane registry and host API `.250` |
| BMC/OOB underlay | `192.168.50.0/24` | relay `.1`, API `.176`, DHCP `.200`, proxy `.210`, Kamaji/DPF VIP `.232`, Zero Trust management API, service registry, and DPF BFB endpoint `.250` |
| Fabric | `10.120.0.0/24` | DPUs `.21`-`.23`, API `.176` |
| Private host links / tenant fabric prefix | `10.123.0.0/24` | one isolated network per DPU/host pair |

The DPU nodes pull their DPF-scheduled service images from the control-plane
registry at `192.168.50.250:32000`. Their Zero Trust bootstrap kubeconfigs use
the same OOB address for the management API, and the MicroK8s serving
certificate includes that explicit VIP. DPU BMC firmware fetches the existing
DPF-generated `bf.cfg` from the BFB service at `192.168.50.250:32662`; no
additional provisioning service is exposed on OOB. BMCs use the relay's
`192.168.50.1:32000` TCP endpoint, which forwards to that registry without
routing the lab subnets on the host. NICo PXE remains in the lab for tenant-host
discovery; it no longer installs the DPU operating system.

This is the example's default address plan, not an image-level contract. The
stack passes the complete topology through cloud-init. On first boot the
control plane renders NICo's site values, updates the MetalLB pools, and
prepares the Multus attachments while the affected stateless deployments are
stopped. It starts API and REST once, after topology and certificate setup;
PXE, DHCP, BMC proxy, and the relay remain stopped until enrollment. The same
runtime values drive Multus, DHCP relay, DNS, PXE, and registry endpoints.
The DPU, BMC, and host images also require their addresses and origins from
that runtime environment. To relocate the lab, update the values
in `nico-bootstrap.vm.yaml` and `vm.yaml` together; the image build does not
need topology-specific edits.

## Preparation and enrollment

The workflow has an explicit boundary between creating the lab and allowing
NICo to discover it. This prevents Site Explorer from finding a machine before
its Expected Machine record exists.

```sh
./examples/nico-local-dpf/prepare.sh
```

Preparation builds the images, starts the complete stack, and waits for the
control plane. The target VMs are running at this point, but NICo's
discovery-facing services are still stopped and no Expected Machines exist.

The example uses the standard `vm` state directory, or the directory selected
by `VM_STATE_DIR`, and builds the lab layer explicitly from the native
`library/nico-dpf-<architecture>` image. DPF-specific image tags, stack and VM names, network
names, build inputs, and Expected Machine names keep it separate from
`nico-local` while allowing both examples to reuse their common library images.
The two examples publish the same loopback ports, so they must not be running
simultaneously unless one stack's port mappings are changed.

```sh
./examples/nico-local-dpf/enroll.sh
```

Enrollment first registers three DPF-enabled Expected Machines, starts the
power controller and DPF watcher, reconciles the runtime API, cluster VIP, and
local OCI Helm repository, then starts one replica of each prepared discovery
service. Startup uses scale-to-zero plus hard deletion for stateless pod
replacement instead of rolling updates; Vault and PostgreSQL are never
included in that path. The watcher configures the QEMU service-network resource
type and only observes the resulting objects; DPF provisions each DPU through
its modeled Redfish BMC, enrolls it in Kamaji, and makes it Ready. `run.sh`
performs both phases in order.

The stack publishes these loopback-only host endpoints:

| Host endpoint | Service |
|---|---|
| `https://nico-api.nico-local.test:18443/admin/` | NICo Core administration UI |
| `http://127.0.0.1:18388/` | NICo REST API |
| `http://127.0.0.1:18082/` | Keycloak |
| `http://127.0.0.1:18088/` | Temporal UI |

The Core certificate is issued for `nico-api.nico-local.test`. Resolve that
name to `127.0.0.1` locally when opening the Core UI.

## Security boundary

This is a disposable debug lab, not a production control plane. The captured
control-plane image retains initialized single-node Vault state and the
Kubernetes secret used to unseal it after a restart. The lab layer also installs
known BMC, UEFI, factory, and Keycloak client credentials. Do not expose the
guest networks or publish the example-only `nico-local-dpf/control-plane`
artifact to an untrusted registry. A dedicated user may replace Vault or rotate all lab
credentials in a derived image, but that is outside this example's acceptance
contract.

## Run the acceptance test

Install the host dependencies and build `vm` first:

```sh
sudo vm host deps --install --build-tools
just build
```

Then run the complete workflow:

```sh
./examples/nico-local-dpf/test.sh
```

The optional argument selects a NICo release tag or full lowercase commit SHA.
It defaults to the revision validated by this example,
`cefabca687c50384d52161eea744349b947fb7ba`. To select a release tag instead:

```sh
./examples/nico-local-dpf/test.sh v2.0.2
```

`NICO_VERSION=v2.0.2 ./examples/nico-local-dpf/test.sh` is equivalent. A positional
argument takes precedence over the environment variable. The separately
patched `bmc-mock` remains on its integrity-checked source pin, so a different
NICo version must remain compatible with that mock and the modeled firmware
policy.

Usable KVM is required for the default source-building workflow. The example
selects amd64 control-plane, BMC, and host images on an x86_64 machine and
arm64 variants on an aarch64 machine; build those images on the target host
rather than cross-emulating the control plane. The first run is intentionally
substantial because it builds the Ubuntu roots, reusable NICo/BMC/DPU layers,
a bootstrap control plane, the preinstalled DPF node image, and then the final
control-plane image with its host PXE artifact.

Running already-built images is separate: the runtime uses KVM when available
and falls back to QEMU software emulation when it is not. Tenant hosts, BMCs,
and the control plane use the lab host's native architecture; ARM64 DPUs use
TCG on an x86_64 host. Every preparation invokes the declared `vm image build`
and `vm stack build` operations; `vm` uses their content hashes to reuse
unchanged images and rebuild only invalidated layers.

The acceptance path verifies:

- all 13 VMs and their guest-local network attachments;
- the native host Scout bundle and host PXE attachment;
- three real tenant-cluster Kubernetes nodes with DPF-owned DPU lifecycle;
- NICo's six mandatory DPUService objects and scheduling of the four locally
  built NICo service workloads;
- the pinned BMC, UEFI, CEC, and NIC firmware inventory from both BMC views;
- DPU restart through its real `bmc-mock` Redfish endpoint;
- MicroK8s and NICo recovery after a control-plane stop/start;
- stable certificates across ordinary restart with no build-time or runtime IP
  SAN leakage; and
- tenant-cluster and scheduled-service recovery after the control-plane restart.

The REST and UI publications are loopback listeners; the host still does not
export or route the lab networks.

Successful tests tear down the disposable lab. Set `NICO_LOCAL_KEEP=true` to
retain it. Repeated runs still submit every image build to `vm`, whose content
hash determines whether the existing image can be reused.

Manual teardown is:

```sh
./examples/nico-local-dpf/down.sh
```
