<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo local lab fidelity boundary

[`examples/nico-local`](../examples/nico-local) creates a self-contained NICo
development cluster and connects twelve additional local VMs to it. Three
systems each contain a host, an arm64 DPU, a host BMC, and a DPU BMC. Private
host/DPU links prevent a host from bypassing its paired DPU, while the
control-plane VM attaches NICo to the shared admin and fabric networks through
guest-local Multus bridges.

The sibling [`examples/nico-local-dpf`](../examples/nico-local-dpf) keeps the
same virtual hardware boundary but uses DPF for DPU lifecycle and service
scheduling. Provisioning mode is encoded by two immutable library artifacts:
the architecture-native `library/nico-dpf-*` images install DPF, while the
`library/nico-pxe-*` images install the explicit `--skip-dpf` path used by
`nico-local`. Each pair shares its matching `library/nico-images-*` payload
layer; none accepts a `USE_DPF` build or runtime switch.

This accepted example favors a reproducible single-workstation deployment:
x86_64 roles use KVM and arm64 DPU roles use TCG. It therefore demonstrates lab
composition, not the performance-oriented heterogeneous-host path in the
[lab model](lab-model.md); split architecture-native stacks are not part of
this example's accepted boundary.

## Production components

The lab runs NVIDIA's public `bmc-mock`, ARM64 `forge-scout`,
`forge-dpu-agent`, and `forge-dhcp-server` components. `bmc-mock` is built from
one exact public `infra-controller` commit with library-owned VM-adapter patches.
Configurable DPU firmware fields are supplied by upstream. Its QEMU hosts use
an example-owned child of the ordinary Ubuntu library image that configures
only the fixed admin and private host-link addresses. They do not run a
synthetic discovery agent or boot NICo's production host Scout artifact. NICo
remains authoritative for BMC discovery, machine identity, lifecycle, VPC
allocation, and VNI selection. The example uses the public NICo APIs, does not
patch the controller or agents, and does not write its database directly.
The ordinary QEMU hosts complete the BMC system model but do not claim
production hardware-discovery coverage: the acceptance path exercises DPU
discovery and enrollment, not synthetic GPU, TPM, disk, or PCIe inventory.

The repository-built `vm daemon` owns local QEMU lifecycle. A BMC can request
power only for its stack-declared `power_target`; the host derives that target
from the calling guest's kernel-reported vsock CID. The BMC never receives a
state path, QMP socket, arbitrary machine selector, or general daemon API.
The reusable BMC boundary also exposes a standard read-only configuration-media
slot. DPF-specific interpretation remains in the local DPF example's Redfish
proxy: it translates the exact DPU-OS `SimpleUpdate` shape into a standard
`ConfigCd` insertion while leaving boot and power with DPF.

## Simulated hardware

Generic QEMU does not emulate BlueField PFs, VFs, representors, firmware VPD,
HBN, or an accelerated dataplane. The reusable-library source tree therefore
contains two independent development boundaries under `library/dpu/shims`:

- `nico-hardware-shim` serves the small authenticated HTTPS NVUE surface used
  by the real DPU agent and projects accepted NICo VNI intent onto OVS;
- `nico-flint`, installed as `flint`, supplies the minimum BlueField-3 firmware
  VPD that real NICo hardware enumeration expects.

Open vSwitch is the HBN/ASIC stand-in. It must fail closed, carry only the VNI
chosen by NICo, and never create a host-side tenant bypass. The shims do not
implement NICo discovery, agent bootstrap, DHCP, Redfish, BMC power control,
or Core behavior.

The reusable `library/dpu` guest layer installs both shim binaries, their
independent service packaging, the real NICo agent and DHCP launcher units, and
the writable HBN layout. A deployment-derived child still owns its live site
trust, OCI payload references, credentials, control-plane defaults, topology,
and decision to enable those services.

That child builds and installs the official ARM64 `forge-scout`, runs the
controller-selected discovery action once after its network, hardware shim,
and DHCP service are ready, and prevents `forge-dpu-agent` from starting until
Scout succeeds. The agent init-container remains responsible for its hardware
snapshot and bootstrap CA; it is not a substitute for Scout's
`DiscoveryCompleted` transition.

The NICo images are grouped under `library/nico/`. The amd64 recipes are
`deps/`, `images/`, `control-plane/`, and `pxe/`; the corresponding ARM64
recipes are `deps-arm64/`, `images-arm64/`, `control-plane-dpf-arm64/`, and
`control-plane-arm64/`. They produce architecture-suffixed
`library/nico-deps-*` and `library/nico-images-*` layers. The fixed
control-plane contracts are the architecture-native
`library/nico-dpf-{amd64,arm64}` and
`library/nico-pxe-{amd64,arm64}` images. They initialize MicroK8s, fetch one
selected upstream NICo tag or full commit, resolve and record its exact commit,
build it, and deploy the retained payload into MicroK8s during image
construction. The DPF variants install the operator, CRDs, and prerequisites,
but defer `DPFOperatorConfig`, `DPUCluster`, and NICo Core DPF activation until
first boot supplies the final site topology. The default NICo version matches
the upstream revision used by
the patched `bmc-mock`; alternate versions do not move that independently
integrity-checked mock pin. Those four images are catalog-owned and can be
published manually under their explicit `latest` tags. The `lab/` recipe
produces the example-owned `nico-local/control-plane:latest` tag; it
deliberately sits outside catalog discovery and is not offered by the manual
publication workflow. It contains the patched BMC mock, static PXE payload,
and lab integration.
At first boot, the runtime topology creates the DPF site resources once; a
later topology mismatch is rejected instead of patching the generated tenant
control plane, kubeconfig, certificates, or keepalived workload. After that VM
starts, the example streams the flattened behavioral DPU image
into it and publishes the DPU disk as a separate runtime PXE layer. The
site-specific DPU CA is therefore not captured in the control-plane image.

Including the Ubuntu root, the reusable control plane has four qcow layers and
the example lab has five. Cloud-init environment values select the final admin
and fabric interfaces, admin address, and MTU. Before each image is captured,
the derivation stages certificate fingerprints and build addresses; the first
runtime boot refreshes those certificates once against the final guest network
identity. Ordinary restarts recreate the guest-local bridges and reuse that
refreshed identity.

The accepted profile couples the admin network `192.168.49.0/24`, internal
MetalLB range `192.168.49.200-192.168.49.220`, external MetalLB range
`192.168.49.221-192.168.49.230`, registry address `192.168.49.250:32000`, BMC
underlay `192.168.50.0/24`, fabric `10.120.0.0/24`, and MTU 1500. The MAC
environment values remain runtime-selectable. The address and MTU variables
construct the bridges, but changing them alone does not rewrite every deployed
NICo, MetalLB, Multus, DHCP, DNS, PXE, and guest input; another topology
requires a derived image that reconciles the complete plan.

Multus gives NICo pods secondary interfaces directly on the guest-local admin
and fabric bridges. This is how DHCP, PXE, BMC, API, and fabric traffic joins
the same guest-visible L2 as the modeled systems without exporting an interface
into the host namespace.

The control-plane and lab images are development artifacts. They retain an
initialized single-node Vault and Kubernetes-managed unseal material, while
the lab adds known disposable BMC, UEFI, factory, and Keycloak client
credentials. They must remain on trusted test networks and are not suitable as
production security baselines. Replacing Vault or rotating every credential in
a derived deployment is permitted but outside this acceptance boundary.

The independent reusable `library/bmc-amd64` and `library/bmc-arm64` guest layers install `bmc-mock` service
packaging, owns its full upstream commit/archive pin and downstream patch, and
installs the image-only `vm-bmc-virsh` Go shim. The patch adds four
generated-machine firmware options, reconciles initial and updated persistent
Redfish boot order through the existing bounded libvirt callback, and makes a
failed reconciliation visible to the originating Redfish mutation. The shim
implements the bounded power verbs plus the `dumpxml --inactive` and `define`
boot-order sequence used for `Pxe` and `UefiHttp` one-shot overrides. The DPF
variant additionally accepts one DPU OS firmware callback that converts the
existing BFB registry configuration into checksummed removable media and uses
the daemon's authenticated media endpoint. It never sends a target identity.
The `vm daemon` process derives the only authorized target from the caller's
CID and `power_target` binding. General libvirt inventory, persistent boot
overrides, direct virsh virtual-media commands, suspend, resume, and NMI are
rejected rather than simulated.

## Acceptance

The recorded checks prove that all 13 VMs and their network attachments exist,
the real DPU Scouts complete discovery, the agents enroll, authenticated
Redfish restarts reach paired DPU processes, hosts 1 and 2 communicate through
the NICo-selected VNI while host 3 remains isolated, and NICo plus the agents
recover after a control-plane restart without leaking transient IP addresses
into the MicroK8s serving certificate. Detailed build, provisioning,
verification, and cleanup commands stay with the
[example README](../examples/nico-local/README.md).

That behavioral result and the BMC power boundary are reproducible from a
clean checkout. NICo source is cloned only while building the `images/` recipe
as the native `library/nico-images-<architecture>` image; the host and the example supply no NICo checkout, Helm,
kubectl, Docker daemon, MicroK8s cluster, registry, or product-image build.
The NICo lab remains vm library/example work; none of its external components
or acceptance results are part of the core vm 1.0 support or release gate.

This contract demonstrates NICo control-plane behavior against behavioral
QEMU hardware. It is not evidence that QEMU reproduces physical BlueField
firmware, PCIe, DMA, offload performance, destructive bare-metal provisioning,
or hardware sanitization.
