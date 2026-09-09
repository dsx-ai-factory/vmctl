<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo DPF bare-hardware acceptance lab

This example builds a ready NICo and DPF deployment, starts three previously
unenrolled modeled systems, and exercises the lab-owner onboarding path. Each
system has a tenant host, an arm64 DPU, a host BMC, and a DPU BMC. Together with
the control plane, [`vm.yaml`](vm.yaml) declares 13 VMs.

The hosts and DPUs start with empty target disks. NICo discovers the systems
through Redfish, DPF selects and installs the DPU image, and NICo PXE installs
the tenant hosts. The final acceptance check creates tenant resources through
NICo's REST API and proves bidirectional HTTP traffic between two provisioned
hosts over the DPF-managed dataplane.

This is a behavioral lab for the real NICo and DPF control paths. It does not
claim that generic QEMU reproduces BlueField PCIe, DMA, firmware, offload
performance, or physical media sanitization.

## Ownership model

The lab follows three rules:

1. NICo and DPF core run from pinned upstream source without downstream source
   patches or agent skip flags.
2. Example code may model only missing hardware or firmware behavior, or adapt
   reachability while preserving a production protocol.
3. Example components do not call one another through private APIs. Each one
   faces a real component or a generic `vm` hardware boundary.

The only downstream core-adjacent source changes are the explicitly authorized
`bmc-mock` patches. They add configurable DPU firmware inventory and standard
ConfigCd removable-media transport to the mock BMC. They do not interpret DPF
objects or mark DPF resources successful.

Example-owned behavioral programs are Go binaries under [`src/`](src/):

| Program | Boundary it models |
|---|---|
| `bmc-proxy` | The required Redfish view of each modeled DPU BMC. It handles the exact DPF `SimpleUpdate`, commits a read-only ConfigCd through the mock BMC, and requests a standard Redfish reset. |
| `firmware-installer` | Network-boot firmware that independently discovers the ConfigCd, validates the selected BFB and `bf.cfg`, installs the qcow2 payload on the empty DPU disk, and reboots. |
| `firmware-media` | Installed-DPU firmware behavior that consumes the still-attached ConfigCd and exposes DPF's exact cloud-init seed to the OS. |
| `host-firmware-installer` | ARM host firmware that consumes NICo's exact imager URL, SHA, and disk arguments, maps only the modeled `/dev/sda` hardware contract to the QEMU target disk, installs the verified image, and reboots. It has no DPF media or BFB contract. |
| `dhcp-relay` | DHCP relay plus the routed admin/OOB gateway, deterministic boot-network leases for the three modeled host firmware NICs, and narrowly scoped DPU bootstrap adaptation. The DPF image contains no Python fallback. |
| `flint`, `mlxconfig`, `mlxprivhost`, `mlxfwreset` | Strict, stateful BlueField firmware command contracts used by the unmodified agent. |
| `devlink`, `mlnx-sf`, `mlxdevm`, `hardware-init` | The missing PF/VF/SF, representor, and discovery hardware surfaces. |
| `host-link` | The transparent QEMU DPU-to-host link. DPF and real HBN own all tenant network behavior. |
| `registry-proxy` | A separate OCI TCP reachability adapter for the OOB address. It forwards to the real registry and has no private example peer. |

The command shims reject unknown devices and invocations and persist the state
that physical firmware would retain. They do not patch NICo or DPF API objects,
write controller status, create kubeadm joins, or short-circuit agent stages.

Two DPU-only diagrams are available:

- the [compact process topology](DPU-PROCESS-TOPOLOGY.svg), with a
  [PNG rendering](DPU-PROCESS-TOPOLOGY.png) and editable
  [Mermaid source](DPU-PROCESS-TOPOLOGY.mmd); and
- the [complete DPU OS topology](DPU-OS-TOPOLOGY.svg), with a
  [PNG rendering](DPU-OS-TOPOLOGY.png) and editable
  [Mermaid source](DPU-OS-TOPOLOGY.mmd).

## Image construction and launch-time work

Deterministic deployment work happens while building the final
`nico-local-dpf/control-plane` image:

- the native Ubuntu, NICo dependency, NICo image, DPF control-plane, BMC, DPU,
  and host-OS layers are built through `vm image build`;
- the pinned NICo/DPF controllers, CRDs, charts, registry content, site
  resources, `DPFOperatorConfig`, and `DPUCluster` are installed;
- the example Go binaries and stable Kubernetes/service wiring are installed;
- the DPU and host OS images are flattened, published into the lab's OCI
  artifact image, and selected through NICo/DPF configuration;
- the Site's image-OS capability, provider IP block, tenant Allocation, and
  cloud-init host OS are created through the real NICo REST API; and
- discovery-facing workloads are captured at zero replicas so the cloned image
  cannot discover hardware during construction.

The DPU artifact is the qcow2 base OS that DPF provisions; DPF's generated
cloud-init then installs and starts its unmodified upstream DPU-agent package
through the normal BFB-registry Debian endpoint. In DPF mode the publisher
appends a printable Redfish software-inventory record before hashing the base
OS. This satisfies DPF's normal BFB inventory validation while remaining
outside the qcow2 format-owned clusters. DPF downloads that exact object and
serves it under its ordinary `.bfb` endpoint; the firmware installer then
installs the same verified object.

First boot does only instance-dependent work. It creates the declared bridges,
regenerates address- and time-bound certificates and signed payloads, attaches
the prepared Kubernetes workloads to the runtime networks, and starts the real
discovery services. It does not redeploy NICo/DPF or create Expected Machines.
The lab credentials are deliberately known and are not rotated; certificate
refresh is for clone portability, not secrecy.

## Owner-visible flow

The complete lifecycle is:

1. `prepare.sh` builds the images, launches [`vm.yaml`](vm.yaml), rotates
   instance-bound material, and waits for a ready NICo/DPF deployment with
   active discovery and no Expected Machines.
2. `enroll.sh` obtains an ordinary Keycloak token and creates three
   DPF-capable Expected Machines through the public NICo REST API.
3. NICo discovers the six BMCs and their host/DPU targets through its normal
   DHCP, Redfish, and Scout paths.
4. DPF creates the BFB and DPU lifecycle objects. Its BFB controller downloads
   the built DPU image and validates the embedded software inventory.
5. DPF sends its normal Redfish `SimpleUpdate` containing the generated BFB and
   `bf.cfg` URLs. `bmc-proxy` validates that exact request, fetches the exact
   `bf.cfg`, writes both selections to a content-addressed ConfigCd through the
   generic BMC media boundary, and requests a DPU reset.
6. On the next network boot, `firmware-installer` discovers the read-only
   medium without contacting the proxy, installs the selected BFB on the empty
   disk, verifies it, and reboots. `firmware-media` supplies DPF's seed to the
   installed OS.
7. The relay gives each declared host firmware NIC the same deterministic
   lab-local lease before and after chainloading the exact NICo
   `aarch64/ipxe.efi` NBP. The NBP's embedded script performs its own DHCP and
   calls NICo's `/api/v0/pxe/boot` endpoint, so NICo selects Scout, the standard
   ARM host imager, or the tenant boot script. This local lease is separate from
   NICo's intentional rejection of direct assigned-host DHCP when a production
   DPU is expected to proxy it. Native firmware DHCP is mirrored to NICo only
   as a discovery observation and NICo's reply is discarded; the relay never
   selects an installer itself.
8. The installed DPU resolves its NICo-assigned machine-interface identity from
   the OOB PXE endpoint and runs the real Scout once to obtain its machine
   certificate. The factory identity is the host-facing PF MAC reported by the
   modeled BMC, not the DPU OS management-interface MAC.
9. The unmodified upstream DPU agent executes its full network, DNS,
   containerd, OVS, kernel, firmware, and kubeadm lifecycle. Missing physical
   BlueField calls reach the strict hardware shims. The agent enrolls the DPU
   into the DPF-managed Kamaji cluster; example code never creates the join.
10. DPF schedules its real service set. NICo PXE installs the selected host OS on
   each empty tenant-host disk.
11. `configure-tenant.sh` reuses the statically provisioned Allocation and host
   OS, then creates the VPC, prefix, and two tenant instances through NICo REST.
   `verify-tenant.sh` proves that the first two hosts receive tenant addresses,
   share the intended VNI, and exchange HTTP traffic in both directions.

The Redfish firmware task reports completion after the modeled BMC has durably
accepted the medium and initiated reset. It is not used as proof that the DPU
finished provisioning. DPF's real agent, Kubernetes node, DPU, and service
states provide that later readiness gate.

## Networks

Admin and hardware-facing OOB traffic are deliberately separate. Each
host/DPU pair also has a private link, so the tenant host cannot bypass its
paired DPU.

| Plane | CIDR | Purpose |
|---|---|---|
| Admin | `192.168.49.0/24` | NICo administration, host discovery/PXE, REST-facing services, and the control-plane registry address. |
| OOB underlay | `192.168.50.0/24` | Host and DPU BMCs, DPU OS management, DPF cluster VIP, BFB service, registry access, and Redfish proxies. |
| Fabric | `10.120.0.0/24` | DPU fabric interfaces and NICo API fabric attachment. |
| Private host links | `10.123.0.0/24` allocation | Three isolated host/DPU links used by the tenant dataplane. |

The control-plane VM connects to admin, OOB, and fabric. Multus gives only the
required real workloads an interface on each bridge. The host exports only the
loopback publications declared in the stack; it does not route these lab
subnets.

Published host endpoints are:

| Host endpoint | Service |
|---|---|
| `https://nico-api.nico-local.test:18443/admin/` | NICo Core administration UI |
| `http://127.0.0.1:18388/` | NICo REST API |
| `http://127.0.0.1:18082/` | Keycloak |
| `http://127.0.0.1:18088/` | Temporal UI |

Resolve `nico-api.nico-local.test` to `127.0.0.1` when opening the Core UI.

## Run the owner journey

Use the installed `vm` client from `PATH`, with its matching user daemon and
working KVM. Install host and image-build dependencies if needed:

```sh
sudo vm host deps --install --build-tools
```

Run each owner-visible phase separately:

```sh
./examples/nico-local-dpf/prepare.sh
./examples/nico-local-dpf/enroll.sh
./examples/nico-local-dpf/provision-dpf.sh
./examples/nico-local-dpf/configure-tenant.sh
./examples/nico-local-dpf/verify.sh
./examples/nico-local-dpf/verify-dpf.sh
./examples/nico-local-dpf/verify-tenant.sh
```

[`run.sh`](run.sh) performs the first four commands. [`test.sh`](test.sh) runs
the focused regressions, complete owner journey, firmware checks, DPF/service
checks, tenant traffic check, target-confined Redfish power check, and
control-plane restart recovery:

```sh
./examples/nico-local-dpf/test.sh
```

An optional argument or `NICO_VERSION` selects a NICo tag or full lowercase
commit SHA. The positional argument wins when both are present. Successful
tests remove every lab VM. Set `NICO_LOCAL_KEEP=true` only for deliberate
manual inspection; failures retain the lab so it can be diagnosed.

The provisioned DPU images keep a lab-only debug account available on the
machine console and over SSH: user `vm`, password `nico-local`. The account has
passwordless `sudo`; direct root login remains disabled. For example:

```sh
vm machine console nico-local-dpf-dpu-1
```

Manual teardown is:

```sh
./examples/nico-local-dpf/down.sh
```

## Acceptance evidence

The E2E test requires all of the following rather than treating one Ready field
as success:

- 13 VMs with the declared disjoint admin, OOB, fabric, and private-link
  attachments;
- three initially empty DPU disks installed from the DPF-selected BFB and exact
  `bf.cfg` media;
- three DPU nodes enrolled by the unmodified upstream agent and reported Ready
  by DPF;
- the complete expected DPF service set, including HBN, DHCP, FMDS, and
  SF/representor-dependent workloads;
- three initially empty tenant-host disks installed by NICo PXE;
- modeled firmware inventory returned through the real Redfish paths;
- target-confined removable-media, reset, and power behavior;
- two NICo-provisioned hosts exchanging bidirectional HTTP over the same DPF
  VNI, without host-side VLAN rewriting; and
- serving-certificate portability plus NICo/DPF/service recovery after a
  control-plane restart.

## Fidelity and security limits

Firmware inventory is deliberately synthetic but internally consistent and is
returned through the production interfaces NICo and DPF use. The hardware
shims model state and failure contracts, not BlueField performance or silicon.
The dataplane uses real Linux interfaces and OVS behavior available in generic
QEMU, not physical offload.

This is a disposable lab, not a production deployment. It contains known BMC,
UEFI, factory, Keycloak, and Vault material. Do not publish the final lab image
to an untrusted registry or expose its networks outside the test host.
