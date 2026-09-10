<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo DPF bare-hardware acceptance lab

This example builds a ready NICo and DPF deployment, starts three previously
unenrolled modeled systems, and exercises the lab-owner onboarding path. Each
system has a tenant host, an arm64 DPU, a host BMC, and a DPU BMC. Together with
the control plane and an FRR ToR, [`vm.yaml`](vm.yaml) declares 14 VMs.

The hosts and DPUs start with empty target disks. NICo discovers the systems
through Redfish, DPF selects and installs the DPU image, and NICo PXE installs
the tenant hosts. The final acceptance check creates tenant resources through
NICo's REST API and proves bidirectional HTTP traffic between two provisioned
hosts over the NICo-programmed, native DPF/HBN dataplane.

This is a behavioral lab for the real NICo and DPF control paths. It does not
claim that generic QEMU reproduces BlueField PCIe, DMA, firmware, offload
performance, or physical media sanitization.

For configuration fidelity work, the separate
[real-HBN acceptance slice](hbn-fidelity/README.md) runs native NVUE/FRR with
multiple overlapping VRFs, real EVPN peering, and route/link failure checks.
The main deployment now uses the same inventory-backed hardware-discovery
adapter in its DPF-managed HBN pods. The separate slice remains useful for
fast routing experiments without bootstrapping NICo and DPF.

The ToR software comes from the reusable
[`library/tor-amd64` / `library/tor-arm64`](../../library/network/tor/README.md)
images, with stock FRR and generic forwarding preinstalled. The example's
`fabric/` child adds only its site BGP configuration and uplink setup.
`prepare.sh` explicitly builds the matching library parent before that child;
children do not rebuild changed parents automatically.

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
| `bmc-proxy` | The required Redfish view of each modeled DPU BMC. It handles the exact DPF `SimpleUpdate`, commits a read-only ConfigCd through the mock BMC, selects the DPU installer with one-shot PXE, and requests a standard Redfish reset. |
| `firmware-installer` | Network-boot firmware that independently discovers the ConfigCd, validates the selected BFB and `bf.cfg`, installs the qcow2 payload on the empty DPU disk, and reboots. |
| `firmware-media` | Installed-DPU firmware behavior that consumes the still-attached ConfigCd and exposes DPF's exact cloud-init seed to the OS. |
| `host-firmware-installer` | ARM host firmware that consumes NICo's exact imager URL, SHA, and disk arguments, maps only the modeled `/dev/sda` hardware contract to the QEMU target disk, installs the verified image, and reboots. It has no DPF media or BFB contract. |
| `dhcp-relay` | DHCP relay plus the routed admin/OOB gateway, deterministic boot-network leases for the three modeled host firmware NICs, and narrowly scoped DPU bootstrap adaptation. The DPF image contains no Python fallback. |
| `flint`, `mlxconfig`, `mlxprivhost`, `mlxfwreset` | Strict, stateful BlueField firmware command contracts used by the unmodified agent. |
| `devlink`, `mlnx-sf`, `mlxdevm`, `hardware-init` | The missing PF/VF/SF, representor, and discovery hardware surfaces. |
| `host-link` | The transparent QEMU DPU-to-host link, userspace OVS mode, and disabled GRO on the modeled `host0` ingress. It does not select tenant policy. |
| `hbn-ip` | Adds auxiliary-device identity to real veth discovery results using the SF inventory and stable kernel alternative names. Native HBN owns configuration and operational state; the adapter does not create routes, VRFs, VXLAN devices, or BGP responses. |
| `platform-detect` | Identifies the modeled DPU as the native HBN `qemu,bluefield` platform. The unchanged ACL tool then installs real Linux rules without synchronizing nonexistent BlueField offload hardware. |
| `ovs-cni` | Adapts modeled SFs to software OVS and adds 50-byte MTU headroom only to modeled `p0_if`/`p1_if` uplinks, then invokes the unchanged shipped CNI handlers. DPF installs the packaged binary through its operator-owned image setting; network definitions remain unmodified. |
| `registry-proxy` | A separate OCI TCP reachability adapter for the OOB address. It forwards to the real registry and has no private example peer. |

The command shims reject unknown devices and invocations and persist the state
that physical firmware would retain. They do not patch NICo or DPF API objects,
write controller status, create kubeadm joins, or short-circuit agent stages.

`nico-hardware-shim` remains in the source tree for the legacy non-DPF image
mode, but is disabled in the main DPF deployment. The agent uses the HBN
Service address and generated credential Secret from NICo's chart render.
The HBN pod mounts `hbn-ip`, `platform-detect`, and the SF inventory directory read-only;
atomic inventory updates remain visible after CNI moves and renames interfaces.
`nl2doca` is explicitly stopped, including on NVUE reload, because this software
model cannot offload. This is not evidence of hardware ACL enforcement.
The DPU OS uses a tmpfiles rule to create the empty service-account mountpoint
under `/run` for the stock LLDP sidecar's read-only host mount. Kubelet still
projects its normal pod token; no token is stored in that host directory.

The HBN hardware adapter leaves Argo self-healing enabled. It strategically
merges only its hardware mounts, preparation container, probes, and `hostPID`,
using a resource-version precondition to reject concurrent chart changes.
Native images, arguments, resources, network annotations, affinity, and the HBN
sidecar remain chart-owned. These additions still need provisioning onto a new
DaemonSet revision; this is not a chart-supported hardware configuration API.

The Go CNI adapter adds exactly 50 bytes to the effective requested MTU for
modeled `p0_if`/`p1_if` SF uplinks. A DPF request of 1500 therefore gives the
Linux SF endpoint and representor an initial MTU of 1550. Native HBN remains
free to configure its endpoint afterward. This is an explicitly approved lab
accommodation for the current IPv4 VXLAN path, not a claim that physical
BlueField MTU accounting has been reproduced. It is not an IPv6-outer-tunnel
or extra-VLAN overhead calculation.

The adapter respects the shipped CNI's `args.cni.mtu` precedence over the NAD
MTU. ADD and CHECK use the same translation, repeated calls do not accumulate
headroom, and DEL does not require MTU headroom validation. Unspecified MTUs
are not invented. Requests above 9165 fail explicitly, keeping the translated
value below the pinned CNI argument limit of 9216. Real devices and host-facing
PF/VF interfaces retain their original CNI-requested MTU. The 1500/1550 budget
assumes 1500-byte tenant packets; it does not configure tenant DHCP or host MTUs.
The retained FNN deployment advertises MTU 9000 through DHCP. Earlier live
tests temporarily kept the first two tenant interfaces at 1500 and their
modeled uplink peers at 1550; authenticated SSH and checksum-verified 8 MiB
transfers passed both ways. That experiment did not correct owner
configuration: lease renewal could restore 9000, and recreated attachments
could lose the manual uplink setting.
Short HTTP responses and fixed-1500-byte pings alone do not prove the
DHCP-advertised tenant MTU works.

Provisioning no longer invokes `configure-hbn-uplink-mtu.sh` or overrides NICo's
service-chain MTUs. That helper remains a legacy, explicit diagnostic for the
retained deployment, where uplinks were set to 9000 for the earlier traffic
pass. Validating the new shim requires deploying its rebuilt CNI image and
testing native 1500-byte service chains; testing only that retained 9000-byte
configuration would not prove this fix. The proposed NICo FNN tenant-MTU core
change and the alternative tenant-OS DHCP MTU override were both rejected;
neither was implemented. Do not add an unsupported `fnn.tenant_mtu` setting,
patch NICo core, or suppress tenant DHCP MTU. The accepted approach is
to honor NICo's 9000-byte tenant MTU and support it throughout the modeled
host-facing path, with at least 9050 bytes on the modeled VXLAN uplinks.
The jumbo path subsequently passed the retained-lab traffic tests: both
directions passed 9000-byte DF pings, authenticated SSH, and checksum-verified
8 MiB transfers within 15 seconds. Captures at both native HBN pods show
9000-byte inner IP packets in 9050-byte outer IPv4/VXLAN packets. The live
host-link bridges/TAPs, tenant interfaces, DPU `host0` ports, and HBN host-PF
representors were set to 9000; the four uplink representors were set to 9050.
Native HBN endpoints stayed at 9216 and no DHCP, tenant OS policy, routing, or
NICo core configuration changed. Those successful runtime settings remain
applied; temporary SSH keys were removed and original key-file hashes checked.

The example now declares MTU 9000 for its three host-link networks and the
DPU `host-link` Go adapter/networkd configuration. These source changes have
regression coverage but have not been rebuilt into images. The retained
`vm` network definitions still say 1500: changing the existing bridges/TAPs
was a user-authorized MTU-only exception because the installed CLI cannot
update a saved network MTU in place. Do not run stack reconciliation or
recreate attachments expecting the manual settings to survive. A fresh stack
will use the new network values, but DPF host-PF serviceMTU is still 1500 and
needs its own durable config/shim solution. The current uplink-only CNI
headroom translation does not fix that boundary by itself.

A September 10 retained-lab comparison held both tenant interfaces temporarily
at 1500 and changed only the four modeled uplink representors. Native HBN's
in-pod uplinks stayed at 9216; no service-chain or NVUE configuration changed.

| Modeled uplink representor MTU | Small ping | 1500-byte DF ping | Authenticated SSH |
|---|---|---|---|
| 1500 | Pass both ways | Fail both ways | Fail both ways |
| 1550 | Pass both ways | Pass both ways | Pass both ways |

Packet captures show a 1500-byte inner IP packet inside a 1550-byte outer
IPv4/VXLAN packet: 20 bytes outer IPv4 + 8 UDP + 8 VXLAN + 14 inner Ethernet.
Do not confuse IP MTU with the capture's Linux cooked-link header length.
This validates the 50-byte modeled-boundary allowance for 1500-byte tenants,
not the separate 9000-byte DHCP setting or a fresh CNI/image rollout.

The first 1500/1550 run timed out transferring 8 MiB through SSH in both
directions. Both modeled DPU `host0` ports had GRO enabled, while their OVS
userspace datapath did not enable TSO. Repeating the same 8 MiB/15-second check
with only those two ports' GRO disabled passed in both directions, including
the expected SHA-256; full-size pings and authenticated SSH also passed.
Receive coalescing on this virtual ingress can merge otherwise valid frames
before software OVS processes them. The `host-link` Go adapter therefore
disables GRO only on `host0`, before attaching it to OVS, and refuses readiness
if that operation fails. It does not alter tenant offloads, MTUs, HBN, or routes.

This is a retained-lab result, not a clean-flow pass. Original MTUs and key
files were restored after the controlled comparisons. A subsequent authorized
live update passed the same checks and intentionally kept 1500/1550/GRO off;
it still removed its temporary SSH keys and verified the original key files.
The later jumbo test above honored the existing DHCP MTU and passed, with no
tenant override. Persistent DPF attachment configuration and rebuilt CNI/DPU
image rollout remain open. See `PLAN.md` for captures, regression tests,
deployment status, and the configuration commit/rebuild plan.

Two historical DPU-only diagrams are available (they predate this native-HBN
switch; use the ownership and network descriptions here for current wiring):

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

## Default site configuration

The image's [site-values generator](../../library/nico/control-plane/prepare-core-values.py)
renders `nico-api-site-config.toml` during image construction and again with
the launch topology. NICo reads it from ConfigMap
`nico-system/nico-api-site-config-files` and creates the DPF service templates
and configurations; DPF and Argo then reconcile their generated workloads.

The default site declares the public HBN 3.4.0 chart and matching container,
its 6 GiB memory request, cached image pull policies, and the HBN user/credential
Secret reference. The agent's supported Helm values declare `/opt/forge` for
certificates and the matching credential reference. The existing mounted
bootstrap CA and topology-derived NICo chart/image registries remain in use.
These declarations make the supported defaults explicit; they do not resolve
the remaining virtual-hardware workarounds.
The FMDS chart also enables its native `compatibilityRestAddress` listener on
port 7777, matching NICo-generated phone-home URLs while retaining the default
port 80 metadata endpoint. No example proxy rewrites cloud-init or phone-home.

The DPF site also declares NICo's typed host-representor intercept inventory:
one host PF (`c0pf0`, peer bridge `br-vpc`, peer patch `phost`) and fourteen
VF endpoints (`c0pf0vf0`–`c0pf0vf13`, bridges `br-vf0`–`br-vf13`). NICo retains
both physical uplinks and derives the SF counts, service interfaces and chains.
The example validates that render; it does not remove p1 or patch the generated
PF interface into another type. The host-link adapter attaches the real
`host0` wire to `br-vpc`; unmodeled VFs have no fabricated Linux netdev.
Patch names use `phost` and `pvf0`–`pvf13` because DPF also uses them as OVSDB
transaction identifiers, which cannot contain hyphens. Existing labs using
`p-host` / `p-vf…` need the site configuration updated and NICo restarted so
its native DPF reconciliation recreates the connections. Do not hand-create
patch ports or modify controller source to hide that configuration error.

DPF mode uses `allow_insecure_discovery = false`, meaning normal source-IP
discovery. This is independent of BMC certificate handling. The agent keeps
its chart-owned arguments and receives no example per-node identity mount.
The separate PXE example retains its integration-test discovery mode.

| Configuration | Authoritative input |
|---|---|
| HBN chart and supported values | `[dpf.services.doca_hbn]` and its `extra_helm_values` tables |
| Agent chart and supported values | `[dpf.services.dpu_agent]` and its `extra_helm_values` tables |
| Host PF/VF intercept inventory | `[vmaas_config.bridging.host_representor_intercept_bridging]`, with typed `dpf_interface` entries |
| Flannel, Multus, or SR-IOV device-plugin chart replacement | `DPFOperatorConfig.spec.flannel.helmChart`, `.multus.helmChart`, or `.sriovDevicePlugin.helmChart` |
| OVS CNI implementation image | `DPFOperatorConfig.spec.ovsCNI.cni.image` |

The chart-replacement hooks are recorded for follow-up; the example retains
the stock DPF charts and selects its packaged OVS CNI through the operator.
DPF 26.4 hard-codes the OVS `dpdk` port
type, the agent chart does not expose the host-network adaptation,
and HBN does not expose `hostPID`. Do not add unsupported Helm values for these
fields. NICo also owns the generated HBN service address, SF counts, and startup
topology; template Helm overrides cannot replace the service configuration that
NICo generates. The remaining deployment patches in `provision-dpf.sh` are
unfinished work, not the desired configuration interface.

At image construction, the virtual-hardware flavor configures p0 and p1 as
Linux `system` ports in the userspace `br-sfc` datapath. DPF preserves those
existing ports and owns their forwarding. The same hardware configuration
retains the site's transparent intercept bridges and uplink metadata. The
image-time script refuses to replace an immutable flavor referenced by an
enrolled DPU; retained clusters require a controlled NICo provisioning migration.

Changing this generator requires explicitly rebuilding the affected
`library/nico-dpf-amd64` or `library/nico-dpf-arm64` parent through `vm image build`
before rebuilding the example child. Treat the layers like Docker images:
building a child does not rebuild its parent from changed source.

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
| API fabric attachment | `10.120.0.0/24` | Existing NICo API attachment; not an in-band path into the tenant fabric. Agent/bootstrap traffic uses OOB. |
| DPU uplinks | IPv6 link-local | Six separate 9216-byte-MTU links, two per DPU, into the FRR ToR. IPv4/IPv6 underlay and EVPN routes are exchanged by real unnumbered eBGP. |
| HBN loopbacks | `10.120.0.240`–`10.120.0.249` | NICo-allocated VTEPs, reached through BGP-learned routes, not statically assigned root-namespace DPU addresses. |
| Private host links | `10.123.0.0/24` allocation | Three isolated host/DPU links used by the tenant dataplane. |

The control-plane VM connects to admin, OOB, and fabric. Multus gives only the
required real workloads an interface on each bridge. The host exports only the
loopback publications declared in the stack; it does not route these lab
subnets.

The ToR uses AS 65000 and preserves EVPN next hops while retaining all route
targets; it does not terminate tenant VNIs. NICo assigns each DPU its own ASN,
VTEP, VRFs, route targets, and host subnets. The configuration follows the
[FRR EVPN](https://docs.frrouting.org/en/latest/evpn.html) and
[BGP](https://docs.frrouting.org/en/latest/bgp.html) interfaces. Each uplink is
point-to-point because a single shared LAN does not model three independent
unnumbered neighbors on one ToR interface. The existing userspace OVS/`system`
port adaptation remains unchanged; this is not a DPDK backend implementation.

## Migrating an existing shim-based lab

This is a **rebuild migration**, not a safe in-place rollout. Rebuild the DPU
OS, its published BFB/control-plane child, and the new fabric image using
`prepare.sh`; then enroll a fresh stack. The full `run.sh` owner journey does
this in order. Existing SFs need recreation to receive persistent alternative
names, and existing DPU NICs still point at the old shared fabric. Do not run
the new provisioning script against an old stack: stopping its shim alone
does not remove its old forwarding rules or change its VM network attachments.
Preserve any required lab data and coordinate with other users before `down.sh`.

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

First build the [packaged CNI image](cni-image/README.md) and set
`NICO_LOCAL_OVS_CNI_ARTIFACTS` to its output directory. The real integration
path requires that artifact; it does not fall back to editing DPF's network
definitions. Run each owner-visible phase separately:

```sh
./examples/nico-local-dpf/prepare.sh
bash ./examples/nico-local-dpf/install-ovs-cni.sh "$NICO_LOCAL_OVS_CNI_ARTIFACTS"
export NICO_LOCAL_OVS_CNI_IMAGE=$(cat "$NICO_LOCAL_OVS_CNI_ARTIFACTS/cni-cluster.ref")
./examples/nico-local-dpf/enroll.sh
./examples/nico-local-dpf/provision-dpf.sh
./examples/nico-local-dpf/configure-tenant.sh
./examples/nico-local-dpf/verify.sh
./examples/nico-local-dpf/verify-dpf.sh
./examples/nico-local-dpf/verify-tenant.sh
```

For a retained deployment where only hosts 1 and 2 are enrolled, set
`NICO_LOCAL_VERIFY_UNALLOCATED_HOST=false` when running `configure-tenant.sh`.
This explicitly omits its third-host precondition and reports that isolation
was not checked. The default and the full `verify-tenant.sh` acceptance still
require all three hosts; a pair-only traffic result is not an isolation pass.

[`run.sh`](run.sh) performs preparation, CNI publication/selection, enrollment,
DPF provisioning and tenant configuration. [`test.sh`](test.sh) runs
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

- 14 VMs with the declared disjoint admin, OOB, point-to-point fabric, and private-link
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
- two NICo-provisioned hosts exchanging bidirectional HTTP and full-sized
  1500-byte packets over native HBN, with real BGP-learned tenant routes;
- three established ToR IPv4/EVPN peers, native HBN VNIs, stopped offload,
  no legacy shim/tunnel, and host 3 isolated in its separate VPC; and
- serving-certificate portability plus NICo/DPF/service recovery after a
  control-plane restart.

## Fidelity and security limits

Firmware inventory is deliberately synthetic but internally consistent and is
returned through the production interfaces NICo and DPF use. The hardware
shims model state and failure contracts, not BlueField performance or silicon.
The dataplane uses real Linux interfaces, kernel VXLAN, and OVS behavior
available in generic QEMU, not physical offload. Native NVUE, ifupdown2, and FRR
own tenant configuration, routing, and operational state. The DPU image loads
the kernel VRF/VXLAN/legacy-firewall modules and permits container supervisors
with the `unconfined` or `runc` peer label to signal the guest's FRR AppArmor
profiles; it does not unload
AppArmor. Routed ACL/security-group enforcement is not a supported fidelity
claim: native `physdev` rules do not reliably match routed veth traffic. VPC
route-target/VRF isolation is tested separately and must not be presented as
proof of ACL enforcement. Physical hardware performance, DPDK offload, and in-band
NICo API reachability through the ToR remain outside this model.

The native routing slice has passed on Spark. The main example's 17 focused
regression workflows, example-owned Go tests, and stack validation pass. The
direct and two-peer FRR slices passed on Spark with the current discovery
adapter. The FRR slice included bidirectional HTTP and full 1500-byte packets,
tenant-specific route withdrawal, link recovery, learned VTEP routes and
EVPN next-hop preservation. That run used the preceding example-only fabric
image. After extracting the reusable ToR library parent, both the ARM64 parent
and its NICo child passed boot/service and VM stop/start checks; the child had
three configured IPv4/EVPN neighbors and 9216-byte uplinks but no HBN peers in
that boot check. Repeat networking against the refactored image chain before
claiming that exact chain is integrated. The new main-deployment wiring still
needs a fresh full NICo/DPF owner-journey run before claiming end-to-end native
HBN acceptance; source tests are not a substitute for that rollout.

On September 10, the retained main NICo/DPF deployment on Spark installed
tenant hosts 1 and 2 and reached native Ready. Both directions passed HTTP
and 1500-byte DF ping (3/3 replies each), using `10.123.0.1` and `10.123.0.3`
over native HBN EVPN VNI 62065. Packet capture confirmed VXLAN encapsulation
and decapsulation through the ToR, and FRR installed the opposite /31 as a BGP
route. This was a repaired retained deployment, not a clean image-to-tenant
replay. Third-host isolation, ACL enforcement, and the next rebuilt image chain
are not covered by that result. See the root `PLAN.md` for repairs and evidence.

This is a disposable lab, not a production deployment. It contains known BMC,
UEFI, factory, Keycloak, and Vault material. Do not publish the final lab image
to an untrusted registry or expose its networks outside the test host.
