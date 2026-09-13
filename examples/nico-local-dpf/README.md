<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo DPF bare-hardware acceptance lab

This example starts a prepared NICo/DPF deployment and three unenrolled modeled
systems. Each system has a tenant host, an arm64 DPU, a host BMC, and a DPU BMC.
Together with the control plane and an FRR ToR, [`vm.yaml`](vm.yaml) declares
14 VMs. Hosts and DPUs begin with empty disks and enter NICo's normal discovery,
installation, and tenant-allocation flows.

The [DPU_OS process diagram](diagrams/README.md) shows host and pod boundaries,
component origins, and calls to external services.

Retained-lab networking has passed on Spark. A fresh end-to-end run of the
current image chain remains required; local regressions and repaired deployments
are not substitutes. See [MTU and receive-offload requirements](#mtu-and-receive-offload-requirements).

## Ownership model

1. NICo and DPF run from pinned upstream source without unauthorized source
   patches or agent skip flags.
2. Example shims model missing hardware/firmware or adapt reachability while
   preserving production protocols. They do not create kubeadm joins, write
   controller status, or short-circuit lifecycle stages.
3. Example components do not call each other through private APIs. Each faces
   a real component or the generic `vm` hardware boundary.

The only authorized downstream source patches are the five distinct
[`bmc-mock` patches](../../library/bmc/bmc-mock/README.md): configurable firmware
inventory, persistent boot order, one-shot boot overrides, ConfigCd media,
and identity-bound one-shot media boot.
They do not interpret DPF objects or report DPF provisioning success.

Example programs live under [`src/<binary>/`](src/):

| Program | Boundary |
|---|---|
| `bmc-proxy` | DPF Redfish `SimpleUpdate`, exact BFB/config selections, read-only ConfigCd insertion, one-shot installer boot, and reset through the mock BMC. |
| `installer-media` | Package the existing ARM installer UKI as bootable read-only media and prepare a copy carrying one exact provisioning request. No VM or lifecycle operations. |
| `firmware-installer` / `firmware-media` | Install the selected DPU BFB from independently discovered media, then expose DPF's exact cloud-init seed to the installed OS. |
| `host-firmware-installer` | Consume NICo's ARM imager URL, digest, and disk arguments; map the modeled disk and install the verified host image. |
| `dhcp-relay` | Routed admin/OOB reachability, deterministic host boot leases, and ARM PXE transport for NICo's unchanged iPXE NBP. It does not choose host or DPU installers. |
| `flint`, `mlxconfig`, `mlxprivhost`, `mlxfwreset` | Strict, stateful BlueField firmware command contracts. |
| `devlink`, `mlnx-sf`, `mlxdevm`, `hardware-init` | PF/VF/SF inventory, representors, and discovery surfaces missing from virtual hardware. |
| `host-link` | Separate PF receive endpoint `hostpf0` into software OVS; preserves the `host0` wire MTU and disables GRO. No tenant routing policy. |
| `vf-link` | Host VF/DPU representor Ethernet channels over the shared PCI wire; outer 802.1ad tags identify hardware functions, not VPCs. |
| `hbn-ip` / `platform-detect` | Hardware discovery and platform identity for native HBN. They do not synthesize routes, VRFs, VXLAN configuration, or BGP responses. |
| `ovs-cni` | Adapt modeled SFs to software OVS and uplink MTU headroom, then call unchanged shipped CNI handlers. |
| `registry-proxy` | OOB TCP reachability to the real OCI registry. |
| `tenant-bgp` | Configure tenant-host FRR from NICo instance metadata for host-to-DPU peering. |

The DPU image runs native DPF only. Native HBN/NVUE, ifupdown2, and FRR own the
tenant dataplane; the inherited legacy NVUE service stays disabled. The agent
uses NICo's generated node-local HBN Service and credential Secret.

The `mlxconfig` shim also handles NPD's MST query when its filename glob reaches
the host unexpanded through `nsenter`. It resolves exactly one supported modeled
MST device and reads the NVConfig DPF actually saved; missing devices or invalid
CPU modes cannot produce a healthy check. The upstream NPD script is unchanged.

HBN mounts the discovery adapters and SF inventory read-only. Its hardware
adaptation keeps Argo self-healing enabled and uses a resource-version guard
when adding mounts, preparation, probes, and `hostPID`. Images, arguments,
resources, network annotations, affinity, and the HBN sidecar stay chart-owned.
These additions still need provisioning onto replacement DaemonSet revisions;
they are not a chart-supported hardware configuration API.

## Image construction and launch-time work

Image construction prepares NICo/DPF controllers, CRDs, charts, registry content,
site resources, the DPU cluster, OS artifacts, and static tenant prerequisites.
It installs the Go shims and captures discovery-facing workloads at zero
replicas. The ToR inherits stock FRR from the reusable
[`library/tor-amd64` / `library/tor-arm64` images](../../library/network/tor/README.md);
the example's `fabric/` child supplies site BGP and uplink configuration.

FMDS uses the pinned NICo source's unchanged ARM64 Dockerfile and NVIDIA
distroless runtime. The image builder only stages the compiled binary at the
upstream Dockerfile's expected path. Its base already supplies BusyBox `ip`
for metadata policy routing; no replacement runtime or iproute2 layer is needed.

The DPU artifact is a qcow2 OS image with printable software inventory appended
outside its format-owned clusters before hashing. DPF validates and serves
that exact object through its ordinary BFB endpoint; the firmware installer
verifies and installs it. DPF's generated cloud-init installs its unmodified
DPU-agent package through the normal BFB-registry Debian endpoint.

First boot applies launch topology, attaches prepared workloads, refreshes
address/time-bound certificates and signed payloads, and starts discovery.
It does not redeploy the stack or create Expected Machines. Known lab
credentials remain unchanged: certificate refresh is for clone portability.

Set `NICO_LOCAL_OVS_CNI_ARTIFACTS` to the directory produced by
[`cni-image/build-image.sh`](cni-image/README.md) before `prepare.sh` or `run.sh`.
The control-plane image build publishes this validated CNI into its local
registry and records the immutable reference. First boot restores that
selection through `DPFOperatorConfig` before discovery starts; no external
CNI installer is needed after launch.

The deps image already enables Multus in the management MicroK8s cluster.
DPF separately installs Multus on DPU workers as they join its tenant cluster.
The DPU image includes the unchanged loopback-only `99-loopback.conf` from
[BlueField's release packaging](https://github.com/Mellanox/bf-release/blob/master/src/99-loopback.conf),
not a standalone Flannel network. Preserve its absent network name: do not
turn this bootstrap configuration into a usable pod network. DPF installs
`00-multus.conf`, which takes precedence and delegates primary networking to
Flannel. Leave `flannelSkipCNIConfigInstallation` at DPF's default (`true`);
no custom Multus chart or management-cluster readiness wait is needed for
this image configuration. A build-time wait has no DPU workers to check,
and zero-desired DaemonSets can report healthy.

Before accepting a fresh E2E, verify that service pods receive their secondary
interfaces on every DPU, including late-joining nodes. Remaining reference-image
assumptions to audit are containerd settings/CNI paths and binaries, kubelet
startup/join behavior, and the OS/runtime version differences (our DPU OS uses
Ubuntu 26.04; DPF's documented reference uses Ubuntu 24.04). These are not
claims that those differences are bugs.

Treat image layers like Docker images. Changed parent source requires an
explicit parent rebuild through `vm image build`, followed by its children;
building a child does not rebuild its parent. Do not change core cache logic
to hide stale parents. For example, site-generator changes require rebuilding
the applicable `library/nico-dpf-amd64` or `library/nico-dpf-arm64` parent before
the example control-plane child. BMC patch changes retain the fixed `-vm` tag
and require rebuilding and republishing the corresponding artifacts.

### Published NodePorts

The lab's application endpoints use unique fixed ports in Kubernetes' default
static NodePort band. Internal controller-owned and LoadBalancer allocations
remain unchanged: automatic allocation prefers the upper band and falls back
to the lower band only if the upper band is exhausted. This is allocation
preference, not an absolute reservation. See the
[Kubernetes allocation policy](https://kubernetes.io/docs/concepts/services-networking/service/#reserve-nodeport-ranges-to-avoid-collisions).

| Endpoint | Guest NodePort | Forwarded host port |
|---|---|---|
| Temporal UI | 30080 | 18088 |
| Adminer | 30081 | — |
| Keycloak | 30082 | 18082 |
| NICo REST API | 30083 | 18388 |
| NICo UI | 30084 | 18443 |
| Stable lab BFB registry | 30085 | — (OOB access) |

Temporal and REST use supported Helm values; the NICo UI, Keycloak and stable
BFB endpoint use the lab's Service manifests. The infrastructure image registry
retains its existing port 32000. No upstream chart template or controller source
is changed. The port-map regression runs with
`bash examples/nico-local-dpf/tests/published-service-readiness/test.sh`.

Changing the BFB endpoint also requires rebuilding the DPU OS (its firmware
media validator checks the address), then exporting it into the rebuilt lab
control-plane image. Manually rebuild the changed DPF parent before its lab
child; child image builds do not automatically rebuild changed parents.
Previously built images and retained deployments keep their old port map.

## Default site configuration

The [site-values generator](../../library/nico/control-plane/prepare-core-values.py)
renders `nico-api-site-config.toml` into
`nico-system/nico-api-site-config-files`. NICo creates service templates and
configurations; DPF and Argo reconcile the generated workloads.

| Configuration | Owner |
|---|---|
| HBN 3.4.0, 6 GiB memory, pull policy, generated credentials | `[dpf.services.doca_hbn]` and supported `extra_helm_values` |
| Agent certificates under `/opt/forge` and HBN credential reference | `[dpf.services.dpu_agent]` and supported `extra_helm_values` |
| Host PF plus fourteen VF intercepts | `[vmaas_config.bridging.host_representor_intercept_bridging]` with typed `dpf_interface` entries |
| Flannel's `oob_net0` interface | Its `DPUService` chart values, set during image construction |
| Packaged OVS CNI | `DPFOperatorConfig.spec.ovsCNI.cni.image` |

HBN's example-only hardware accommodations live in the source-owned
[`src/hbn-chart/`](src/hbn-chart/README.md), shared with the upstream HBN test
fixture. The example control-plane build publishes it to the lab registry and
selects it through NICo's supported chart fields; first boot restores that
selection before NICo starts. Native HBN images and networking values are
unchanged. `provision-dpf.sh` checks the resulting chart render instead of
patching HBN's DaemonSet. Retained deployments require explicit publication,
site selection and a coordinated NICo restart; local source changes do not
update an already-running cluster.

The [hardware-consumer chart](src/dpu-hardware-chart/README.md) similarly gives
native SFC and SR-IOV device-plugin pods the host's modeled sysfs view through
DPFOperatorConfig chart overrides. This replaces the old one-shot device-plugin
DaemonSet patch; the image build and first boot select the same artifact.

The intercepts connect `c0pf0` through `br-vpc/phost` and
`c0pf0vf0`–`c0pf0vf13` through `br-vf0/pvf0`–`br-vf13/pvf13`.
Patch names must be valid OVSDB transaction identifiers: do not use hyphens.
Both physical uplinks and the native SF counts remain intact; unused VFs do
not acquire fabricated netdevs. The hardware flavor supplies software
`system` ports in userspace OVS; DPF owns forwarding on them.

DPF mode uses normal source-IP discovery (`allow_insecure_discovery = false`).
The agent retains chart-owned arguments and has no example per-node identity
mount. FMDS keeps its normal port 80 metadata endpoint and enables its native
port 7777 phone-home compatibility listener; no proxy rewrites cloud-init.

DPF 26.4 generates `dpdk` network definitions; the CNI adapts only modeled
devices without rewriting those definitions. Do not invent unsupported chart
values for `hostPID` or agent host networking. Runtime provisioning still
contains legacy agent-repair and Flannel-repair logic alongside the hardware
adapters; separating that migration logic is a follow-up, not part of this
cleanup. DPF alone owns removal of its pod-IPAM `invalid-network` gate.

## Owner-visible flow

1. `prepare.sh` builds and launches the prepared deployment with active
   discovery and no Expected Machines.
2. `enroll.sh` uses a normal Keycloak token and public NICo REST calls to
   register three DPF-capable Expected Machines. NICo discovers their BMCs and
   targets through DHCP, Redfish, and Scout.
3. DPF validates the BFB and sends Redfish `SimpleUpdate` with its BFB and
   `bf.cfg` URLs. The proxy passes those exact selections through ConfigCd and
   requests one-shot installer boot and reset.
4. DPU firmware independently discovers the media, verifies and installs the
   image, and reboots. The media consumer supplies DPF's cloud-init seed.
   Real Scout resolves NICo identity and obtains the machine certificate;
   factory identity is the host-facing PF MAC, not the management NIC MAC.
5. The unmodified DPU agent executes its firmware, networking, containerd,
   kernel, OVS, and kubeadm lifecycle and joins the DPF-managed Kamaji cluster.
   DPF schedules the real HBN, DHCP, FMDS, LLDP, and other services.
6. Host firmware receives the same deterministic lease before and after
   chainloading NICo's exact `aarch64/ipxe.efi`. Its embedded script obtains
   the second lease and calls `/api/v0/pxe/boot`; NICo chooses Scout, imager,
   or tenant boot. NICo PXE installs the selected host OS.
7. `configure-tenant.sh` reuses the prepared Allocation/OS and creates the
   shared VPC, prefix, and first two instances through NICo REST.
   `verify-tenant.sh` checks native routes, two-way traffic, and host-3 isolation.

Host boot-network leases are lab network configuration, separate from NICo's
assigned-host DHCP lifecycle policy. Firmware discovery observations are
mirrored to NICo without using its replies as competing leases. There is no
timed installer fallback.

The DHCP relay reads its `admin` and `oob` addresses from the attached interfaces;
the pod init container owns IPv4 forwarding. The host lease map is the single
source of host identity, with no second hard-coded host list. The DPF relay pod
passes five settings: host leases, site DNS, host architecture, and two PXE
server addresses. Existing stack fields remain unchanged; legacy relay-address
and OOB boot-URL variables are not consumed by this binary.

For ARM PXE clients whose NICo DHCP response omits a boot filename, the relay
supplies the TFTP copy of NICo's unchanged `aarch64/ipxe.efi`. It preserves an
existing upstream boot filename and does not inject boot information for HTTP
boot, OS, or BMC clients. There is no DPU MAC list or installer filename in the
relay. NICo's embedded iPXE script and boot API retain normal boot selection.

**Full E2E validation pending:** explicit DPF installation now uses the merged
specific-media boot-once capability. The proxy prepares and inserts bootable
ConfigCd media, reads its exact `Oem.VM.MediaId`, and calls the BMC's explicit
`VM.BootOnce` action with both that ID and its image URL. The BMC selects and
boots the medium without changing ordinary Redfish boot policy. Neither the
proxy nor the relay redirects normal NICo PXE into the installer. The installer
remains hosted as an artifact; hosting its bytes does not select it for boot.

### Installer-media preparation

The example-owned [`installer-media`](src/installer-media/main.go) Go binary
uses the existing Go disk library to package an ARM64 UKI in a GPT EFI System
Partition at `/EFI/BOOT/BOOTAA64.EFI`. It requires the embedded kernel and initrd,
preserves the EFI bytes, and adds no iPXE dispatcher or NICo/DPF controller.
The current installer profile is reused; its optional hardware utilities have
not yet been trimmed. This is a disk/virtio-block boot medium, not an optical ISO.

During the control-plane image build, the recipe prepares
`/usr/share/nico-local/boot-artifacts/dpu-installer-template.img` and installs
the packaging binary as `/usr/local/libexec/nico-local-installer-media`.
The template is reusable and contains no installation request. Per-install
preparation copies it and writes `/NICO/REQUEST.JSON` on the same partition;
the source template is not modified. Both output operations refuse to overwrite
an existing file. They do not mount filesystems or invoke hypervisor tools.

The version-1 request contains `version`, `request_id` (32 lowercase hexadecimal
characters), the exact `bfb_url`, and the exact `bf_cfg` string. The proxy stores
prepared media under `/var/lib/nico-local/dpf-media`; the BFB URL, configuration
URL, and exact configuration identify a request. Retrying those inputs retains
its random operation ID across restarts. An intentional reinstall requires a
new provisioning request (configuration URL or content), even for the same OS.
The BMC retains identical media and does not replay a reserved or started boot;
an uncertain boot requires inspection. After verifying its disk write, the
installer records the operation ID in `/NICO/INSTALLED` on the installed OS's
EFI partition. A repeated completed operation reboots without writing the OS.

The installer and installed-OS configuration reader can read this file directly
from the attached medium, without mounting or executing its contents. Legacy
ConfigCd remains readable for configuration compatibility, but installation
requires identified bootable media. Before writing, the installer requires an
unmounted, writable whole virtio disk, distinct from its medium, with no active
block-device holders. The installed-OS reader includes the operation ID
in cloud-init identity, so retries remain stable and a new installation can
receive a fresh identity. The medium can stay attached for configuration after
its one-shot boot selection is consumed; a second media slot is not required.

Local tests cover packaging, exact payload preservation, invalid inputs,
no-overwrite behavior, both readers, identity-bound BMC/proxy requests, completion
replay, and target guards. Their synthetic EFI fixtures are
metadata-only and are never executed. On Spark, the rebuilt image passed fresh
control-plane readiness and request preparation with the actual ARM installer
template; preparation preserved its digest. NICo API and PXE were ready, and
DPF accepted the rebuilt BFB. The first fresh run exposed a pending network-once
selection conflicting with media-once. Explicitly cancelling that pending
selection allowed DPU 1 to boot the ARM medium, install the OS, record its
completion marker, and reboot into the installed OS. The corresponding BMC
adapter correction and regression test are included. The corrected BMC image
has been deployed to all three DPU BMCs; all three DPUs subsequently installed
through DPF without manual boot selection and joined its Kubernetes cluster.
The retained deployment has three Ready DPUs and service workloads, plus two
Ready tenant instances. Full E2E validation remains outstanding, and the cached
control-plane image must be rebuilt before a clean-flow test.
No NICo, DPF, or vmctl core patch is included in this work.

Treat images like Docker layers: manually rebuild a changed parent using `vm`
before rebuilding its children. Changing a Go binary outside a parent's recipe
directory must not be assumed to rebuild that parent automatically; do not
change the builder/cache implementation to compensate.

The DPU image enables containerd's `image_pull_with_sync_fs` and
`use_local_image_pull` settings so image unpacking is flushed before a pull
reports success. This protects newly unpacked files across NICo's power cycles;
it does not replace overlayfs, containerd, or Kubernetes. The retained run exposed
zero-byte executables in two cached FMDS snapshots despite intact image blobs;
a fresh synchronized unpack restored them. The timing suggests unflushed data
at power-off, but that crash mechanism has not been independently reproduced.
Changed DPU image settings require an explicit DPU OS and descendant rebuild.

Before tenant allocation, `run.sh` verifies both service readiness and each
agent's `carbide_dpu_agent_fmds_external_connected` metric. The pinned agent can
fall back permanently to embedded metadata if its external FMDS connection
fails at startup; a Ready agent pod does not prove the host-facing FMDS has
configuration. The retained run required restarting agents 2 and 3 after FMDS
recovery, then retrying host 2's cloud-init discovery. This check detects that
failure; it does not fix the upstream fallback or automatically restart agents.

The retained hosts passed bidirectional 1500-byte, do-not-fragment pings after
recovery. NICo's handling of a native NVUE no-op initially left host 2 Configuring:
revision 8 reported `pending` with `config apply executed with no config diff`,
and NVUE's comparison with `applied` returned `{}`. NICo nevertheless waited for
`applied` and timed out. A user-authorized, live-only recovery temporarily changed
the loopback description on DPUs 2 and 3; NICo restored the exact original
configuration through genuinely applied revisions, and both tenant instances
became Ready. This workaround is not installed by the example. No NICo source
patch or fabricated status was used; the upstream bug can recur after an agent
restart. Full E2E and restart validation remain outstanding.

A completed Redfish firmware task means the mock BMC accepted media and
initiated reset, not that provisioning finished. The real agent, Kubernetes
node, DPU, and service states provide the subsequent readiness checks.

## Networks

| Plane | Addressing | Purpose |
|---|---|---|
| Admin | `192.168.49.0/24` | NICo administration, host discovery/PXE, REST services, registry |
| OOB underlay | `192.168.50.0/24` | BMCs, DPU management, DPF cluster VIP, BFB, registry, Redfish |
| API fabric attachment | `10.120.0.0/24` | Existing API attachment, not tenant in-band API reachability |
| DPU uplinks | IPv6 link-local | Six separate 9216-byte links into the ToR; unnumbered BGP/EVPN |
| HBN loopbacks | `10.120.0.240`–`10.120.0.249` | NICo-allocated VTEPs reached through learned routes |
| Private host links | `10.123.0.0/24` allocation | Three separate 9000-byte host/DPU wires with tenant /31 peers |

Tenant hosts cannot bypass their paired DPUs. NICo assigns the DPU ASNs,
VTEPs, VRFs, route targets, and host subnets. The ToR uses AS 65000, retains
route targets, and preserves EVPN next hops; it does not terminate tenant VNIs.
The development host publishes only the stack's loopback endpoints, not
routes into these lab subnets. Agent/bootstrap traffic uses OOB.

## MTU and receive-offload requirements

The CNI adds exactly 50 bytes to the effective requested MTU for modeled
`p0_if`/`p1_if` uplinks: 1500 becomes 1550, and 9000 becomes 9050.
It preserves upstream `args.cni.mtu` precedence, applies the same translation
for ADD/CHECK without accumulation, and leaves DEL, unspecified MTUs, real
devices, and host-facing interface MTUs alone. Requests above 9165 fail.

The allowance is for IPv4 VXLAN: 20 bytes IPv4 + 8 UDP + 8 VXLAN + 14 inner
Ethernet. It does not claim physical BlueField accounting, IPv6 outer-tunnel,
or extra-VLAN overhead fidelity.

A controlled retained-lab comparison held tenant interfaces at 1500 and
native HBN uplinks at 9216, changing only modeled uplink representors:

| Representor MTU | Small ping | 1500-byte DF ping | Authenticated SSH |
|---|---|---|---|
| 1500 | Pass both ways | Fail both ways | Fail both ways |
| 1550 | Pass both ways | Pass both ways | Pass both ways |

An 8 MiB SSH transfer still timed out with `host0` GRO enabled. Disabling
GRO only on that modeled ingress made checksum-verified transfers pass both
ways within 15 seconds. Software OVS lacked userspace TSO; coalesced ingress
frames could exceed its packet budget. The `host-link` adapter now disables
GRO before attachment and refuses readiness if that operation fails.

NICo's retained FNN deployment advertises tenant MTU 9000. Honor that lease;
do not suppress DHCP MTU, add an unsupported `fnn.tenant_mtu` key, or patch
NICo core. The retained jumbo test passed two-way 9000-byte DF pings, SSH,
and checksum-verified 8 MiB transfers with 9000-byte host paths and 9050-byte
uplink representors. Captures confirmed 9000-byte inner and 9050-byte outer
packets while native HBN uplinks remained at 9216.

The checkout sets host-link networks and `host0` to 9000, but the uplink-only
CNI translation does not raise host-PF service-chain MTUs. That durable
config/shim boundary and the rebuilt image rollout still need validation.
Manual bridge/TAP/representor changes in retained labs are not durable
configuration. Small HTTP responses or fixed-1500-byte pings do not prove
that the DHCP-advertised jumbo MTU works after attachment recreation.

## Run the owner journey

Use the installed `vm` from `PATH`, its matching user daemon, and working KVM.
Install dependencies if needed:

```sh
sudo vm host deps --install --build-tools
```

Build the [packaged CNI image](cni-image/README.md) first and set
`NICO_LOCAL_OVS_CNI_ARTIFACTS` to its output directory. From the repository
root, run the phases separately:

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

`verify-dpf.sh` requires three DPF `OperationalReady` DPUs, healthy node-problem
checks, three Ready Kubernetes nodes, and a fully available OVS CNI rollout of
the selected immutable image. These must remain healthy across a 30-second
observation window; a changed boot ID or unhealthy poll restarts that window.
`NICO_LOCAL_DPF_WAIT_SECONDS` bounds this gate (default 900 seconds), and
`NICO_LOCAL_DPF_STABLE_SECONDS` sets the observation window (default 30).
On timeout it records DPF/node/DaemonSet status, events, and current/previous
OVS pod logs. Individual Kubernetes requests are bounded too. It does not repair
the deployment or treat a reboot as evidence that the services will recover.

[`run.sh`](run.sh) combines preparation through tenant configuration.
[`test.sh`](test.sh) additionally runs focused regressions, firmware/service
checks, tenant traffic, target-confined Redfish power control, and
control-plane restart recovery:

```sh
./examples/nico-local-dpf/test.sh
```

An optional argument or `NICO_VERSION` selects a tag/full commit; the argument
wins. `prepare.sh` owns one temporary workspace, cleaned on success, failure,
or handled interruption. `NICO_LOCAL_INPUT_DIR` selects its staging parent;
existing caller files are preserved.

Successful E2E tests remove the lab unless `NICO_LOCAL_KEEP=true`; failures
retain it for diagnosis. Manual teardown is:

```sh
./examples/nico-local-dpf/down.sh
```

For a retained pair-only deployment,
`NICO_LOCAL_VERIFY_UNALLOCATED_HOST=false` omits `configure-tenant.sh`'s
third-host precondition and reports that isolation was not checked. It does
not waive the full verifier's three-host requirement.

Old shim-based labs need a coordinated rebuild/re-enrollment, not an assumed
in-place upgrade: existing SFs, NIC attachments, and forwarding rules can
outlive source changes. Preserve required data before teardown. This cleanup
does not modify an existing deployment.

## Debug access

| Host endpoint | Service |
|---|---|
| `https://nico-api.nico-local.test:18443/admin/` | NICo Core UI |
| `http://127.0.0.1:18388/` | NICo REST API |
| `http://127.0.0.1:18082/` | Keycloak |
| `http://127.0.0.1:18088/` | Temporal UI |

Resolve `nico-api.nico-local.test` to `127.0.0.1`. DPU console/SSH credentials
are `vm` / `nico-local`, with passwordless sudo and direct root login disabled:

```sh
vm machine console nico-local-dpf-dpu-1
```

## Acceptance and fidelity limits

Acceptance requires empty-disk installation, real DPU/node/service readiness,
native BGP-learned routes and VNIs, both uplinks on all three DPUs, two-way
tenant traffic, third-host isolation, and certificate/service restart recovery.
The current tenant verifier checks HTTP and 1500-byte DF pings; the jumbo/SSH
evidence above comes from additional retained-lab tests, not that fixed-size
automated check. A new clean flow must validate the actual DHCP MTU too.

The [HBN fidelity slice](hbn-fidelity/README.md) retains fast native NVUE/FRR
tests for overlapping VRFs, EVPN, route withdrawal, link recovery, and
next-hop preservation. The [CNI attachment slice](cni-attachment/README.md)
provides focused attachment/lifecycle checks without a full NICo deployment.

Firmware inventory is synthetic but internally consistent. This lab does not
model BlueField PCIe/DMA, physical sanitization, offload performance, or DPDK.
`nl2doca` remains stopped, including on NVUE reload. AppArmor stays enabled
with scoped supervisor-signal allowances; the LLDP host mountpoint is empty
and does not replace kubelet's projected service-account token.

Routed ACL/security-group enforcement is not a supported claim: native
`physdev` rules do not reliably match routed veth traffic. VRF/route-target
isolation is tested separately and is not proof of ACL enforcement. Tenant
in-band NICo API reachability through the ToR is also outside this model.

This is a disposable lab with known BMC, UEFI, factory, Keycloak, and Vault
material. Do not publish it to an untrusted registry or expose its networks
outside the test host.
