<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo DPF bare-hardware lab

A prepared NICo/DPF control plane, an FRR ToR, and two modeled systems by default:
each has a tenant host, an ARM64 DPU, and two BMCs. [vm.yaml](vm.yaml) defines
the default 10 VMs. Hosts and DPUs start with empty disks and use native discovery,
provisioning, and tenant allocation.

DPU OS images and installation target disks are 32 GiB, providing space for
container images and logs. Rebuild both images for fresh deployments to use
this capacity; existing DPU disks are not resized by this recipe change.

Set `NICO_LOCAL_HOST_COUNT` to choose 2–7 systems before a fresh deployment.
The ToR allows 16 managed NIC slots: each DPU needs two and the mandatory
control-plane uplink needs one. The egress NIC uses a separate slot.
Each adds a host, DPU, two BMCs, a host link, and two ToR uplinks. The scripts
render `output/stack.yaml` from `vm.yaml` and retain its count for later commands;
Python 3 with PyYAML is required. This is not live scaling: change the count
only after teardown. Count changes alone do not require rebuilding images.
The rendered DPUs use TCG with CPU model `max` on x86 hosts so DOCA OVS has
the required ARM atomics; native ARM hosts use KVM with CPU model `host`.

Full unassisted E2E acceptance remains incomplete. Component readiness and
successful retained-lab networking are not substitutes for a clean full run.

The software-forwarding flavors disable DOCA initialization, DPDK initialization,
and hardware offload. Native `p0`/`p1` ports use OVS `type=system` with DPDK
options cleared. Multiport, native mlx5 topology and NVConfig remain intact.
DPF/HBN bridges use the kernel `system` datapath, while the device backend has
its own `netdev` datapath. Two userspace OVS instances cannot share the same
`ovs-netdev` interface. The DPF OVS service uses the preserved Ubuntu software
binary rather than the vendor DOCA binary. The SFC adapter translates native
physical-port recreation as well as modeled VF providers.

The native mlx5 uplinks are named `p0` and `p1`; the virtio fabric transports
are named `p0virt` and `p1virt`. The DPU image initializes both native PCI
functions in switchdev before hardware discovery and the DPF agent. This
creates PCI-owned PF representors for DPF discovery; physical uplink devlink
entries may remain auxiliary-owned. Native netdev and auxiliary sysfs objects
are not overlaid by the legacy hardware shim.

The DPU OS ships `mlx5-backend.service`, which discovers the server PCI
attachment and drains its packet BAR into guest TAPs. DPF boot starts the
service after naming the virtio transports. A private software OVS instance
connects `mlx5d0` to `p0virt` on `br-mlx5-wire`, and `mlx5b0` to `p1virt`
on `br-mlx5-wire1`. Each bridge has independent flow rules, a `netdev` datapath and
`hw-offload=false`. Its database is `/run/mlx5-ovs/db.sock`; Ubuntu OVS binaries
are preserved under `/opt/mlx5-ovs` before DPF installs its own DOCA OVS.
The DPF-facing OVS also runs in software, with DOCA and DPDK initialization
disabled by the flavor.
Building the backend requires an ARM64 C compiler (`aarch64-linux-gnu-gcc`,
or `DPU_CC`) because PCI MMIO access requires CGO.

Forwarding DOCA flow-programming requests to the server remains unfinished.
The backend supplies both physical uplinks' packet transport, not full DOCA offload. Run
`library/dpu/tests/mlx5-backend/packet.py` as root inside a deployed DPU to
verify a tagged frame traverses native `p0` through the server and software OVS
to `p0virt`. Validate naming and PCI discovery on a running deployment with:

```sh
bash examples/nico-local-dpf/tests/native-switchdev/live-test.sh nico-local-dpf-dpu-1 nico-local-dpf-dpu-2
```

## Run

Use the installed `vm` from PATH, its matching user daemon, and working KVM.
Confirm the client/daemon paths match before VM operations:

```sh
command -v vm
systemctl --user show vm-daemon.service -p MainPID -p ExecStart
```

Install missing build dependencies with `sudo vm host deps --install --build-tools`.
Build the [packaged CNI image](cni-image/README.md), then from the repository root:

```sh
export NICO_LOCAL_OVS_CNI_ARTIFACTS=/absolute/path/to/cni-build-output
./examples/nico-local-dpf/run.sh
```

`run.sh` prepares the images/lab, enrolls hardware, provisions and verifies
DPF, then configures tenants. An optional argument or `NICO_VERSION` selects
a tag/full commit; the argument wins.

`NICO_LOCAL_DPF_ENROLL_WAIT_SECONDS` sets the per-DPU node-enrollment deadline
(default 3600 seconds for emulated ARM). Queries are bounded, progress is
reported periodically and on phase changes, and DPF errors fail early.
`NICO_LOCAL_DPF_WAIT_SECONDS` sets DPU readiness and service waits (default
2700 seconds). The run logs UTC stage timings and both DPUs' provisioning
milestones; these are high-level observations, not CPU profiles.
`NICO_LOCAL_VPC_WAIT_SECONDS` bounds each host's discovery and initialization
waits and each tenant resource's readiness wait (default 1800 seconds). DPU
readiness can precede host discovery, so allocation refreshes the REST inventory
until each host appears and finishes initialization before requesting an instance.

For the full test flow, use `test.sh` instead of starting a second run:

```sh
./examples/nico-local-dpf/test.sh
```

It runs local regressions, provisioning, firmware/media/power checks, tenant
traffic and control-plane restart recovery. Confirm earlier tests have stopped
before starting another. Successful runs remove the lab unless
`NICO_LOCAL_KEEP=true`; failures retain it for diagnosis. Clean up with:

```sh
./examples/nico-local-dpf/down.sh
```

## Ownership and boot flow

NICo/DPF run pinned upstream software. Go shims under [src/](src/) model only
missing hardware/firmware or protocol-preserving reachability. No fabricated
joins, controller status, installer fallbacks or private shim-to-shim APIs.
The only authorized downstream source patches are the five distinct
[bmc-mock patches](../../library/bmc/bmc-mock/README.md).

Host firmware chainloads NICo's unchanged ARM iPXE NBP; its embedded script
calls NICo's boot API to select Scout, imager or tenant boot. DPF's Redfish
update selects the exact BFB/config; the BMC boots installer media once,
the installer writes the DPU OS, and the installed OS consumes DPF's seed.
Native agents perform discovery and cluster enrollment.

The lab BFB contains an LZ4-compressed tar of the raw disk, a checksum manifest,
and readable DPF inventory. QCOW2 conversion runs once in the image build;
the Go DPU installer stream-decompresses with Linux direct I/O, flushes the disk,
and verifies the raw bytes by reading them back. Interrupted HTTP downloads resume
using validated byte ranges; existing gzip BFBs remain readable.

Native HBN/NVUE/FRR own routing; DPF/SFC own service chains and Argo owns their
workloads. The legacy NVUE mock is disabled. Example-owned packaging is shared
between the main deployment and focused tests:

| Artifact | Hardware accommodation |
|---|---|
| [HBN chart](src/hbn-chart/README.md) | Discovery mounts and native HBN initialization/probes |
| [Hardware-consumer chart](src/dpu-hardware-chart/README.md) | Native SFC/device-plugin access to modeled sysfs and OVS sockets |
| [OVS CNI image](cni-image/README.md) | Native SF software ports and uplink MTU headroom |
| [OVSDB adapter](src/ovsdb-proxy/README.md) | Uplink, SF, and modeled VF software ports created by SFC |

## Images and configuration

Build time prepares controllers, charts, registry content, cluster configuration,
OS artifacts and shims. First boot supplies launch addresses, refreshes
address/time-bound certificates and signed payloads, and starts prepared
workloads. Known lab credentials remain unchanged.

The control-plane image publishes/selects the CNI and example charts; first
boot restores selection before discovery. Provisioning also reasserts the
agent's chart-owned settings through a Kubernetes DaemonSet patch, without
changing NICo source. For separate provisioning/verification commands, export
`NICO_LOCAL_OVS_CNI_IMAGE` from the guest file
`/usr/share/nico-local/ovs-cni/cni-cluster.ref`.

The single-node API uses Kubernetes `Recreate` rollout configuration, reapplied
after image-owned Helm upgrades. Its upstream chart source is unchanged.

Treat images like Docker images: explicitly rebuild changed parents with
`vm image build`, then their children. A child never rebuilds its parent.
Changes outside a build directory (including shared chart/Go source) can
require an explicit force rebuild. Local edits do not update running VMs.

The management deps image enables Multus. DPU images start with loopback-only
`99-loopback.conf`; DPF installs `00-multus.conf` with its Flannel delegate.
Do not install a competing standalone Flannel CNI configuration.

The example DPU image disables `needrestart` kernel-upgrade inspection, which
is slow under ARM emulation. Service/library checks remain enabled, but this
lab no longer reports pending kernel upgrades through `needrestart`.

Each tenant host receives 8 GiB of RAM and each DPU receives 12 GiB. The tenant-host budget includes
the native Scout PXE loader and its in-memory root filesystem.

## Networking and limits

Admin uses `192.168.49.0/24`; OOB uses `192.168.50.0/24`.
Service VIPs use `192.168.51.0/24`. The control-plane image build reads its
topology from the rendered stack and bakes the Helm configuration and DNS
records into the image. First boot validates those settings rather than
changing VIPs. Changing the captured control-plane topology, attachment
addresses, host inventory, or host architecture requires rebuilding the lab image.

Keep configuration in the image whenever its inputs are available during the
build. Startup should validate that configuration and activate services, rather
than patching a generic image into the desired lab.

| Image build | Startup work and why it remains |
| --- | --- |
| Service VIPs, DNS records, Helm site configuration | Create bridges for the actual VM interfaces |
| BFB, HBN/hardware chart, and CNI selection | Refresh cloned certificates, unseal Vault, and publish the current site root |
| PXE URLs, DHCP settings, Multus definitions, and pod attachment annotations | Start the stopped applications after their bridges exist; check their actual attachments |
| DPF API/BFB endpoints, Argo repository, and Flannel interface selection | Start BMC proxies and discover current neighbors; install trust for the newly generated proxy certificate |
| Packaged artifacts and application templates | Wait for authenticated Temporal readiness, initialize site agents, and seed credentials against the running identity services |

Image finalization captures attached applications at zero replicas. First boot
does not reapply the baked chart selections or rewrite those pod templates.
DPF catalog reconciliation and the registry CA update still follow API startup,
because they depend on its current catalog and freshly generated trust. Legacy
images without the build markers retain the prior setup path.
Hosts have no virtio network attachments: provisioning and tenant traffic use
the native mlx5 host function. The control plane retains its admin attachment
and DPUs retain their OOB management attachments.
Each host's /31 peers with its DPU. Two independent uplinks per DPU peer with the
[stock-FRR ToR](../../library/network/tor/README.md) using unnumbered BGP/EVPN.
NICo assigns tenant networks and VTEPs. The ToR terminates discovered L3VNIs
only to provide routed access to the shared control-plane services.
The fabric image provides IPv4 NAT for cluster traffic routed into its DPU and
control-plane links. On each boot it discovers the management default-route
interface, enables forwarding, and atomically installs masquerading in its own
`nico_cluster_nat` nftables table before declaring readiness. It preserves other
firewall tables and does not restrict NAT to one tenant allocation. FRR announces
the existing IPv4 default route to the DPU peers; the MetalLB peer's export filter
continues to deny all routes. IPv6 is not masqueraded.
Cluster nodes must route egress through the ToR, and the ToR must have return
routes to their source addresses. This does not change nodes that already use
their own management egress.
The ToR also always connects to `nico-local-dpf-fabric`, the control plane's
`nico-vm-fabric` segment. This separate 1500-byte service-facing uplink has MAC
`52:54:00:30:00:fe`; boot discovers it by MAC and names it `cp-uplink`. Missing
this link fails fabric readiness. DPU links retain their order and 9216-byte MTU.
The intended service path is tenant host → DPU tenant VRF → VXLAN over the
fabric → ToR → control-plane fabric interface → DNS/PXE services.
`prepare.sh` and `configure-tenant.sh` run `configure-service-uplink.py` to persist
transit addresses and the CP return route in systemd-networkd drop-ins. The
transit defaults to `10.125.0.0/30` (ToR `.1`, CP `.2`), overridable through
`NICO_LOCAL_PROVISIONING_TRANSIT_CIDR`; it must not overlap the site or lab
networks. The return route uses the same `NICO_LOCAL_TENANT_IP_PREFIX` and
`NICO_LOCAL_VPC_PREFIX_LENGTH` as tenant allocation (default `10.123.0.0/29`).
Keep these settings consistent across preparation and allocation. Changing an
installed routing drop-in fails with a migration hint, preserving retained routes.
The drop-ins survive reboot and regeneration of the CP base network file.

After transit setup, `prepare.sh` and `configure-tenant.sh` configure and verify
MetalLB BGP peering: the control-plane speaker uses ASN 64512 and the ToR uses
ASN 65000. `configure-service-bgp.py` reads the two live MetalLB pools and selects
the single control-plane node. The fabric image installs the FRR configuration
helper; rebuilding the generic ToR parent is unnecessary. The resulting managed
block persists in `/etc/frr/frr.conf`, survives fabric boot configuration, and
applies the additional FRR configuration without restarting DPU sessions.
Changing its peer or pool filter requires a planned migration; rerunning identical configuration is safe.

MetalLB retains L2 advertisements and additionally advertises individual service
`/32` routes over the transit. The ToR accepts only host routes within
`vip-pool-internal` and `vip-pool-external`, and exports no routes to MetalLB.
The ToR does not join Kubernetes. These are service VIP routes, not pod CIDRs.
Check the session and installed routes with:

```sh
python3 examples/nico-local-dpf/verify-service-bgp.py
```

For an isolated MicroK8s/MetalLB and actual fabric-image acceptance run:

```sh
vm image build -t nico-local-dpf/fabric:latest examples/nico-local-dpf/fabric
python3 examples/nico-local-dpf/tests/service-bgp/run.py
```

This requires the native `library/nico-deps` image and downloads the MetalLB
addon and a small HTTP workload. It removes its test stack on success or failure.
Local configuration regressions run with `bash examples/nico-local-dpf/tests/cp-uplink/test.sh`.
NAT regressions run with `python3 examples/nico-local-dpf/tests/fabric-nat/test.py`;
the fabric-routing acceptance workflow also checks both peers' NAT egress.

The DPF example restores PXE's `LoadBalancer` services with
`externalTrafficPolicy: Local` and removes the direct admin Multus attachments
from PXE and API, so host replies follow the routed return path. OOB attachments
remain available for provisioning, and API retains its fabric attachment. The generic
NICo lab's direct-bridge setup is unchanged.

The ToR image runs `nico-local-evpn-gateway.timer` every five seconds. Its
reconciler reads FRR's remote type-5 EVPN routes and creates a Linux VRF,
bridge, and VXLAN device for each advertised admin or tenant L3VNI. No VNI is
embedded in the image. FRR manages learned prefixes, VTEPs, router MACs and
FDB entries. Service VIPs are selectively imported from the default VRF and
advertised with NICo's service route target; return traffic uses the matching
destination VNI. Tenant contexts import their specific route target, not every
tenant sharing the global service-return target. Withdrawn contexts are removed
after a 60-second grace period; failed discovery does not withdraw configuration.
The lab rejects overlapping prefixes across VNIs because its shared service
return path has no tenant-specific NAT or session mapping.

After DPF services become healthy, `run.sh` runs `configure-admin-gateway.py`
to discover admin host addresses and persist control-plane return routes. The
ToR needs no Kubernetes credentials and no workflow-driven FRR restart.
Service VIPs use `192.168.51.0/24`, separate from the hosts' admin subnet
`192.168.49.0/24` and OOB subnet `192.168.50.0/24`. Hosts route service traffic
through their admin gateway; no proxy ARP is needed. The service address suffixes
are retained (PXE `.201`, recursive DNS `.206`, API `.221`).

Before Scout discovery and allocation, `configure-tenant.sh` waits for
`verify-admin-routes.py`. The gate verifies installed PXE, DNS, and API service
routes in every HBN admin VRF, the ToR's host return routes, and the control
plane's host return routes. It also fetches part of the real iPXE image over
the ToR's provisioning transit and requires stable checks before continuing.
Failures report the missing route and stop allocation. This is routing and
service readiness, not a host-facing DOCA dataplane probe. It does not restart
hosts that exhausted firmware boot before the gateway was configured; those
remain visible as Scout-discovery failures in the E2E test.

This covers both admin and tenant return forwarding. The image does not bake
in allocated VNIs, tenant route targets, or host prefixes.
Tenant DNS/PXE access and LL registration are not established by link readiness.

Rebuild the fabric image before deploying this topology. Existing VMs are not
modified by editing or rendering these files. Retained eight-host stacks remain
readable by the workflow helpers, but cannot be rendered as fresh deployments
with this topology; migration requires a separately planned topology change.

Its fabric-port network configuration precedes the generic runtime DHCP rule,
and the ToR parent preserves FRR's routes and next hops when networkd restarts.

Modeled uplink CNI MTU is requested MTU + 50 for IPv4 VXLAN; tenant MTU is
unchanged. HBN uplink and host PF/VF representors use hardware MTU 9216,
including when CNI initially requests 1500 and HBN later raises its endpoint.
Host wires use 9000. The host-link shim disables GRO for software OVS. Validate the actual DHCP-advertised MTU:
the automated tenant verifier's 1500-byte pings do not prove jumbo/SSH success.
Tenant allocation and traffic checks use hosts 1 and 2; additional hosts are
enrolled and DPF-verified but left unallocated. Third-host isolation is not tested.

Firmware inventory is synthetic. This does not model PCIe/DMA, physical
sanitization, DPDK/DOCA offload performance, routed ACL/security-group
enforcement, or tenant in-band API access through the ToR. VRF isolation is
not proof of ACL enforcement.

## Debug and focused tests

| Endpoint on the VM host | Service |
|---|---|
| `https://nico-api.nico-local.test:18443/admin/` | NICo UI |
| `http://127.0.0.1:18388/` | REST API |
| `http://127.0.0.1:18082/` | Keycloak |
| `http://127.0.0.1:18088/` | Temporal UI |

Resolve `nico-api.nico-local.test` to `127.0.0.1`. DPU console/SSH login:
`vm` / `nico-local`, passwordless sudo, direct root login disabled.
Use `vm machine console nico-local-dpf-dpu-1`.

Focused workflows: [CNI attachment](cni-attachment/README.md) and
[upstream HBN tests](hbn-upstream/README.md). These have narrower acceptance
criteria than the full lab.

The [fabric routing regression](tests/fabric-routing/README.md) uses two FRR
peers to verify learned kernel routes and bidirectional traffic across networkd
reconfiguration and restart, without restarting FRR or deploying NICo.

The [SimX experiment](simx/README.md) prepares standalone ECPF or paired
host/DPU configuration and probes native mlx5 inventory. Runtime integration
and functional SimX compatibility remain unverified.

Both [zero-trust and trusted-host flavor YAMLs](flavors/README.md) are included
under `flavors/`. NICo continues to select its generated zero-trust flavor.
Trusted-host provisioning remains experimental; the
[investigation](trusted-host-investigation.md) records the remaining requirements.

The DPF control-plane bootstrap seeds per-DPU BMC credentials as `root` /
`0penBmc` for the configured host count before enrollment. The disposable BMC
mocks reset their account state on restart; pre-seeding avoids discovery rotating
the DPU password away from that default. DPU Redfish verification scripts use the
same default. Existing deployments with rotated credentials need their per-DPU
records updated through NICo's credential API, which also clears authentication
lockouts; rebuilding the example does not repair an already-provisioned database.

This disposable lab contains known credentials and signing material.
Do not expose it to untrusted networks or publish its images to an untrusted registry.

### VMaaS host defaults

The managed hosts default to 8 vCPUs and 32 GiB each; the control plane uses
32 vCPUs and 48 GiB. On native ARM, hosts use `machine_type: virt,virtualization=on`, `cpu_model: host,sve=off`, and
`/opt/qemu-efi-aarch64/QEMU_EFI.fd`. Install EL2-capable edk2 2025.11 firmware
at that path and use QEMU 10.1+ with a nested-KVM-capable host kernel before
starting this stack. Station uses `kvm-arm.mode=nested`. These ARM defaults
are in `vm.yaml`; `render-stack.py` selects the existing native x86 machine
and firmware settings when run on x86. It preserves VMaaS sizing on both
architectures. An x86 host must independently expose VMX/SVM to its guests.

Changing only `machine_type` uses a full stop/start through `vm stack up`,
preserving the host identity and disk. CPU model and firmware changes still
require recreation through the normal stack lifecycle. Check guest KVM initialization
and `/dev/kvm` before deploying VMaaS workloads. The setting does not install
KubeVirt or provision tenant instances. Image build CPU and memory defaults
remain independent of these runtime allocations.

### DPU GRO

The DPU image enables `nico-local-disable-gro.timer` at boot. It disables
Generic Receive Offload (GRO) on non-loopback interfaces in the DPU and its
pod network namespaces, including HBN endpoints and representors. Each pass
rediscovers namespaces and interfaces, so pod recreation is covered within
15 seconds after the preceding pass completes. The control-plane and host
images are unchanged. This is a software data-path accommodation, not a
BlueField performance setting.

Inspect failures with `journalctl -u nico-local-disable-gro.service` inside
the DPU. A failed pass is reported; the timer retries with fresh discovery.
Run the local regression tests with:

```bash
python3 examples/nico-local-dpf/tests/disable-gro/test.py
```

## Tested Spark native DOCA profile

The three-host profile from the October 3 bandwidth test uses the unified mlx5
device directly on both fabric links, vendor DOCA OVS and the unchanged stock
OVS CNI. Both the DPU OS and NICo agent use checksum-pinned vendor MFT
4.34.1 Flint for firmware inventory; the device supplies its software release
and persistent factory MAC through firmware registers. It retains the virtio bootstrap/OOB links. It uses 1 vCPU/8 GiB per host,
8 vCPUs/12 GiB per DPU and 16 vCPUs/32 GiB for the control plane.

On Spark, export the stock CNI, then use the normal build and provisioning flow:

```sh
output=$(mktemp -d /tmp/nico-stock-cni.XXXXXXXX)
bash examples/nico-local-dpf/cni-image/export-stock.sh "$output"
export NICO_LOCAL_OVS_CNI_ARTIFACTS="$output"
export NICO_LOCAL_PROFILE=spark
export NICO_LOCAL_HOST_COUNT=3
bash examples/nico-local-dpf/run.sh
```

This builds new images and provisions a fresh lab. It does not migrate a running
software deployment. The renderer is also available for inspection with
`python3 examples/nico-local-dpf/render-spark.py`; run it on Spark when using
its generated firmware paths. No stack schema fields are added by the profile.

The profile selects [DOCA flavor v4](flavors/doca-on-v4.yaml) during image
construction. HBN chart 0.1.7 and native OVS use MTU 9100 on transports so
DOCA's extra 50 bytes fit the modeled 9216 limit. Native SF interfaces are
excluded from the base image's broad DHCP match. The control-plane transit
and service BGP setup remain part of the normal tenant workflow.

Measured host 1 → host 2: **1.331 Gbit/s**; reverse: **1.225 Gbit/s**.
Each run used one TCP stream for 30 seconds after a 3-second warmup, default
MSS, and had zero retransmits. Both hosts used `mlx5_core` on `ens19np0`.
Unfragmented 1500- and 9000-byte IP packets passed in both directions.

The live test required acknowledgement of completed DPU reboots and one NICo
DPU-agent restart after it fell back to embedded FMDS before external FMDS
started. These NICo lifecycle issues are not fixed by this profile. Host 2's
REST instance status was still Provisioning at test completion, despite a
working tenant network. The locally updated build workflow has regression
coverage but has not yet undergone a fresh full image build and deployment.
