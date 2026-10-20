<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo and Netris VPC example

This example specifies a lab in which NICo provisions two DPU-backed compute
hosts and Netris manages two fabric switches and a plain NFS
storage attachment.
The default ToRs use Ubuntu ARM64/KVM with native Linux forwarding and FRR.
The Netris 4.18 NVUE agent runs under FEX inside each switch. See
[ARM switch setup](images/arm-switch.md) for build inputs and qualification limits.
The [Arista vEOS64 experiment](images/arista-veos.md) remains available. The demonstration creates two tenant VPCs: Host 1 reaches NFS through its DPU
and the fabric; Host 2 belongs to the other VPC and cannot reach that storage.

Status: the default topology uses two ToRs and a shared OOB bridge. The third
vEOS OOB switch is tabled; its standalone experiment remains available. NICo
retains the BMC gateway and provisioning services. BMCs use a derived image
with the mock container preloaded and runtime pulls disabled.

On spark5, both tenant instances reached Ready and passed NFSv4.2 write,
fsync/readback, cross-host reads, and root-squash checks through NICo-owned DPUs
and the Netris fabric. The tests passed again after reboot with both temporary
host admin links disabled. See [live deployment notes](live-deployment-notes.md)
for the exact configuration, evidence, and remaining boot workarounds, and
[VNI flow](vni-flow.md) for the control-plane design.

The successful Spark5 NFS deployment uses the licensed Netris 4.6 controller
and 4.18 switch agents. A fresh Spark4 deployment now passes Netris 4.18
controller startup, boot-time license application and readback, switch enrollment,
and DPU/inter-ToR BGP checks. Spark4 also passed the two-VPC NFS test: VPC 1
mounted, wrote, fsynced and read back data; VPC 2 reached its own DPU gateway
but could not connect to storage TCP or mount NFS; VPC 1 passed again afterward.
Each probe disabled the tested host's temporary admin link, then restored it.
Netris Server Clusters allocated VNIs 3 and 8, which NICo used unchanged.
Runtime cache, boot and routing workarounds remain necessary; see the live notes.
The root stack references the cached controller image. NICo owns both DPUs; Netris Server Cluster membership
covers the storage server.

See [the spark2 build results](build-results.md) for image IDs, reused parents,
validation results, and remaining vendor inputs.

## Deploy from one stack file

[`vm.yaml`](vm.yaml) is the complete deployment definition. It owns both
controllers, both fabric switches, two compute hosts, two DPUs, four BMCs,
NFS storage, the shared mlx5 and board-power devices, every network, and the
persistent NFS data volume. There is no separate controller-only deployment.
The NICo image input generator reads its topology settings from this same file.

Build the required images on the target ARM64/KVM host using the component
recipes below. The ARM switch requires the offline payload described in
[ARM switch setup](images/arm-switch.md) and the pinned software inputs. With those images present, use the installed `vm`
client matching its user daemon. Both must support stack format `0.6` (including
explicit empty NIC lists); older clients cannot validate this topology:

```sh
# NETRIS_LICENSE_KEY must already be exported in this shell.
vm stack -f examples/nico-netris/vm.yaml validate
vm stack -f examples/nico-netris/vm.yaml up
vm stack -f examples/nico-netris/vm.yaml ps
```

The controller receives `NETRIS_LICENSE_KEY` through
`vms.nico-netris-demo-netris.env.NETRIS_LICENSE_KEY.valueFrom.env` at creation.
For a multiline license, pass `base64:` followed by its single-line base64
encoding; the guest helper decodes it before applying and verifying the key.
The encoded value is still sensitive license material.
Export the variable in the shell running `vm stack up`; do not put its value
in YAML, image inputs, or source control. The runtime license service waits for
bootstrap, applies the key through `/api/v2/license`, and verifies the stored
value without logging it. It retries failures and reapplies on subsequent boots.
This is the existing [guest environment](../../docs/guest-environment.md)
contract: the value is persisted in VM state and the root-only guest environment
file, not a protected secret store. Changing a stack environment value requires
recreation; do not recreate the working demo merely to rotate a license.

New controller images include `netris-license.service`. For older cached images,
`run-demo.py` installs the same public service/helper files without rebuilding,
and requires successful license activation before switch enrollment. A manually
started cached controller can receive those files with:

```sh
python3 examples/nico-netris/tests/netris-offline/prepare.py \
  --machine nico-netris-demo-netris --helpers-only --license-on-boot
vm shell nico-netris-demo-netris -- sudo systemctl start netris-license.service
```

The key must already have been delivered in `/etc/vm/environment` at VM creation.
The helper refresh does not supply a key or restart the controller bootstrap.

The stack stays running. To remove it explicitly:

```sh
vm stack -f examples/nico-netris/vm.yaml down
```

The 32 GiB `nfs-data` volume is attached only to storage. Initialize and configure
it using the storage procedure below before enabling exports. Compute hosts
have only their native mlx5 attachment; storage has only its ToR-2 attachment.
Neither has automatic internet egress or a management NIC that bypasses the
fabric. The shared OOB bridge connects the controllers, DPU management, BMCs,
and switch management ports. NICo keeps its provisioning services.

### Temporary admin attachment used on spark5

The successful live flow temporarily added an `admin` NIC to each compute host
(MACs `02:00:00:01:aa:02` and `02:00:00:02:aa:02`) to download Scout and the
existing tenant OS without traversing the slow emulated ToRs. This is a live
workaround, not an extra NIC in the default stack above. It also required NICo
DHCP leases, a PXE admin attachment, controller return routes, and boot overrides;
copying only the NIC entries is insufficient. The exact sequence and rollback
are in [live deployment notes](live-deployment-notes.md).

After installation, explicit routes send metadata (`169.254.169.254/32`) and
NFS (`198.18.250.10/32`) through each DPU using the tenant source address, because
the admin default route otherwise wins. Both admin links were disabled for the
final NFS qualification and restored afterward. The admin NICs remain attached
on spark5; the default stack does not yet automate this workaround. The working
mount is `/mnt/nico-netris-nfs-qualification` on both hosts. Firmware disk boot
needed a one-time Redfish `Hdd` override after the normal PXE exit fell through
to IPv6/HTTP network boot. Do not treat the live result as a clean, unattended
reproduction from the default stack.

| Fabric switch | Port | Peer |
| --- | --- | --- |
| ToR-1 | swp1–swp2 | DPU-1 uplinks |
| ToR-1 | swp3–swp4 | DPU-2 uplinks |
| ToR-1 | swp5 | ToR-2 swp1 |
| ToR-1 | swp6 | NICo fabric interface |
| ToR-2 | swp2 | NFS storage 1 |
| ToR-2 | swp3 | NFS storage 2 |

NICo publishes its API and Keycloak on host ports 19388 and 19082. Both
controllers' runtime identities and credentials remain outside reusable images.
The topology uses 100 GiB guest RAM; leave additional host headroom.
The ARM64 roles, including both ToRs, use KVM; the Netris controller uses x86 emulation.
The root Netris controller uses 8 vCPUs and 16 GiB of memory, matching the
isolated Spark4 qualification. The full lab still needs qualification at this sizing.

## Controller and switch qualification

On a fresh deployment host, the runner starts the complete stack, prepares the
controllers and switch management, registers expected machines and the Netris
site, enrolls the switches, and registers the inter-switch underlay link:

```sh
python3 examples/nico-netris/run-demo.py
```

It retains the stack on completion or failure and refuses to adopt a running
stack. Use `--probe-only` for controller API checks, or `--cleanup` for disposable
qualification. `--extended-checks` also runs the BMC and fabric fixtures.
Infrastructure checks return 2 when they pass: they do not qualify tenant NFS.

The NICo controller is a small example-owned child of the shared lab image:
`nico-netris/nico-controller-lab` uses `library/nico/lab-arm64/build` unchanged
apart from its imported DPU/host payloads. `nico-controller/build` packages the
same shared OOB/DNS helpers into the final `nico-netris/nico-controller` image.
Its early networking service configures the OOB bridge and pins the management
API advertised address and certificate identities to `192.168.50.250`, the
Kubernetes Service IP, localhost, and the required DNS names. Both kubelite and
the certificate watcher require this service before starting. Hosted DPU VIPs
therefore cannot enter the management certificate through host IP discovery.
Localhost API access remains enabled. It applies DNS settings after
certificate refresh, before control-plane preparation starts. The shared first
boot then owns application activation, PXE site-root publication, and successful
initialization. The host runner does not upload NICo configuration scripts.

The final Packer recipe declares default readiness and health probes. Both are
read-only: they check successful initialization, completed cloud-init and
certificate refresh, certificate/API stability, active discovery deployments,
and the OOB address. `vm.yaml` enables `wait_ready` and inherits those defaults.
The runner also checks `vm health` before qualification. These controller checks
do not establish tenant provisioning or NFS isolation.

Changing packaged startup code requires rebuilding the shared lab parent when
it changed, then the final controller child, and creating a fresh VM. The build
script performs both stages using the normal image cache. Shared helper sources
are staged into the child recipe before cache lookup. Existing VM probe
registrations and files do not change when the image tag is rebuilt.

The library already supplies the routed PXE/API attachments, while stack
`power_target` ownership supplies BMC power control through the daemon. The
upstream ToR configuration scripts are not interchangeable with Netris-managed
switch configuration: service BGP, transit/return routes and DPU boot peering
must use the enrolled Netris inventory and actual ASNs.

After onboarding the storage server/template, DPU peering, boot-service policy,
NICo machines, OS image and provider IP block, run the ordered tenant flow:

```sh
python3 examples/nico-netris/run-demo.py --tenant-flow /path/to/tenant-plan.json
```

See [tenant flow](tenant-flow.md) for the runtime API inputs and prerequisites.
The plan references existing inventory; `vm.yaml` remains the single deployment
stack. Both Netris clusters start empty. NICo receives their allocated VNIs,
SSH installs the per-VPC routing policy, and NICo provisions both hosts before
storage joins VPC 1. Netris never takes ownership of the compute DPUs.
BGP sessions are shared; the synced route-target policy is per VPC. The proposed
[fabric-wide extension](vni-flow.md#fabric-wide-integration-shared-sessions-per-vpc-policy)
applies that existing policy on all participating switches. The current script
still targets ToR2; this broader distribution is not yet implemented.

The controller guest serves `netris.nico-netris.test` through its existing
systemd-resolved listener on the management address, `192.168.50.2`. Enrollment
creates an owned `nico-netris-management` inventory profile using that DNS
server and copies the default profile's fabric, timezone, SSH, and NTP settings.
Both switches use this profile: the Arista agent replaces bootstrap `ip host`
entries when applying configuration, so those entries alone cannot keep the
controller reachable after enrollment.

`fabric-topology.py` registers ToR1 swp5 ↔ ToR2 swp1 through the
Netris Link API. It resolves current port IDs, accepts the same enabled link
on repeated runs, and refuses conflicting links. This underlay step is separate
from cluster membership and does not configure NICo-owned DPU endpoints.

The integration uses [Netris Server Clusters](https://www.netris.io/docs/en/latest/server-cluster.html).
Netris allocates the cluster's VPC and derives its VNets from the selected
Server Cluster Template. The example no longer creates an empty standalone
VNet or chooses a VLAN/VNI/route target independently of the cluster.
`server-cluster.py` resolves controller-assigned IDs, validates ownership and
connected template NICs, and reads back membership. Reconciliation updates only
membership and labels on an owned cluster; the site, template, and VPC are not
replaced. Removing storage from the desired membership supports the subsequent
NFS isolation check, but API readback alone does not prove packet isolation.

The ordered flow uses two clusters and attaches only dedicated storage to the
first. NICo-owned compute hosts are not Netris cluster members.
The membership API also supports shared storage explicitly: Netris then tags
Ethernet traffic, so configure the storage guest's VLAN interface before using
shared membership. Do not silently mark the existing untagged NFS endpoint as
shared. Shared membership with an L3VPN template is rejected because Netris
ignores L3VPN entries for shared endpoints.

**Topology completeness is not integration acceptance.** The checked-in stack
now contains all 14 VMs, but automatic compute/DPU provisioning through this
fabric, NICo/Netris tenant mapping, and end-to-end tenant NFS remain unqualified.
Starting the VMs does not configure those controller-owned services. On spark5, licensing and controller-driven configuration changes on both ToRs
have passed. Cluster templates, compute/storage onboarding, and the routed
tenant handoff remain prerequisites. Matching VPC/VNet names do not connect them.

Exit 1 means a qualification stage failed. Exit 2 means the implemented checks
passed but the end-to-end integration remains unqualified. There is currently
no successful end-to-end demo exit.

Run the focused regressions and controller-input checks with:

```sh
python3 -m unittest discover -s examples/nico-netris/tests/demo -p 'test_*.py'
python3 examples/nico-netris/nico-controller/test-inputs.py
```

## Components

| Image specification | Runtime instances | Proposed local image name |
| --- | ---: | --- |
| [ARM software switch](images/arm-switch.md) | 2 | `nico-netris/arm-switch:nfs-r3-20261016` |
| [Netris controller](images/netris-controller.md) | 1 | `nico-netris/netris-controller-cached` |
| [NICo DPF controller](images/nico-controller.md) | 1 | `nico-netris/nico-controller` |
| [Compute target and installed OS](images/compute.md) | 2 | `nico-netris/compute-target`, `nico-netris/compute-os` |
| [DPU target and installed OS](images/dpu.md) | 2 | `nico-netris/dpu-target`, `nico-netris/dpu-os` |
| [NFS storage](images/nfs-storage.md) | 2 | `nico-netris/nfs-storage` |
| [BMC](images/bmc.md) | 4 | `nico-netris/bmc-cached` |

The root stack defines 14 runtime VMs. Target disks and installed OS payloads are distinct
artifacts, not additional VMs. Both switches share one image; switch identity
and port roles belong to deployment configuration.

## Wiring and ownership

See [Server Clusters and VNI flow](vni-flow.md) for API ownership, identifier
allocation, packet flow, and the unimplemented NICo-to-Netris tenant handoff.

```text
compute-1 -- DPU-1 == ToR-1 -- ToR-2 -- NFS storage
compute-2 -- DPU-2 == ToR-1

Netris ------- OOB bridge ------- NICo OOB
                |    |
           ToR management ports
                |
          four BMC interfaces
```

Each `==` represents the DPU's two independent uplinks into ToR-1. Every
physical-style link gets its own managed L2 network. Storage has one tenant
NIC into ToR-2. Management networks must not bridge tenant traffic. The NICo
controller also needs a service-facing attachment for routed provisioning.

NICo/DPF/HBN owns compute and DPU lifecycle, provisioning, HBN configuration,
and tenant routing. Netris owns switch configuration and Server Cluster
membership, including storage. The integration must not enroll the DPUs with
Netris, install a Netris DPU agent, or create Netris-managed DPU inventory.
The membership adapter rejects server records with Netris DPU inventory.
The integration maps the tenant allocation to a Netris Server Cluster and its
server membership. Netris owns the underlying network primitives through the
selected template. The NICo/DPF tenant-to-fabric routing contract and onboarding
of those DPU-backed server NICs remain unresolved; matching cluster and NICo
VPC names alone do not connect the networks.
Keep DPU fabric uplinks as the routed connection owned by NICo/DPF; do not
reinterpret them as ordinary untagged tenant access ports merely to satisfy a
Server Cluster Template. Resolve the tenant-to-fabric routing contract before
onboarding the compute NIC mappings. Do not let two controllers independently
reconcile the same DPU interfaces.

The existing FRR ToR also handles provisioning routes, tenant/service route
exchange, and NAT. Replacing it requires a supported design for each function,
including PXE, DNS, API return routes, and build/provisioning egress. Copying its
Linux gateway scripts into a Netris-managed SONiC switch is not the design.

## Common image contract

Use existing `vm image build` recipes and image metadata conventions. These
specifications introduce no stack schema fields. Build parents explicitly
before children; use the installed client matching the daemon for VM work.

Record source version, source checksum, architecture, parent identity, package
versions, and input hashes with every artifact. Vendor inputs must be pinned
and verified before building. Publish only when requested, under
`nvcr.io/0494871591892252/devtech-core/<repository>:<tag>`; use resolved digests
in reproducible deployments. Check vendor redistribution rights before publishing
their payloads. Proposed local names above do not assert that images exist.

Keep enrollment tokens, license secrets, API credentials, machine identities,
and tenant allocations out of reusable layers. Supply runtime credentials through
the established secure provisioning mechanism. Clear build identities and verify
that separate instances have separate host keys and controller identities.

Use native ARM64/KVM for the existing DPU path. SONiC and Netris architecture
support must be established from the chosen vendor artifacts. If they require
amd64, the current experiment uses TCG software emulation on spark2. Validate
boot and actual forwarding before relying on that path. Emulation results do
not establish physical-switch performance or hardware offload behavior.

## Acceptance sequence

1. Qualify switch boot, port mapping, agent enrollment, and actual VXLAN forwarding.
2. Bring up both switches and Netris; verify the inter-switch underlay and EVPN.
3. Verify provisioning-service routes before NICo discovers and provisions hosts.
4. Allocate both hosts to one tenant, onboard their Netris Server objects and
   physical NIC links, and reconcile a Server Cluster containing both hosts and
   storage. Verify the template-derived VPC/VNets and actual port configuration.
5. Mount NFSv4 from both hosts, write and read back checksummed data across the
   fabric, and verify that the management plane provides no alternate path.
6. Remove storage membership or move it to another VPC; new NFS connections must
   fail while management remains available. Restore membership and recheck access.
7. Restart controllers and switches and verify reconciliation and data persistence.

Image readiness checks below are narrower than these lab acceptance checks.

## Build ARM64 components

Use a native ARM64 host with KVM and the installed `vm` matching its daemon.
Build the Ubuntu ARM64 and BMC ARM64 library parents first. Keep the full
checkout on the build host: recipes stage their source before cache lookup and
compile image-owned helpers inside the guest only on a cache miss.

```sh
# Optionally set NICO_NETRIS_UBUNTU_PARENT to an existing immutable image hash.
bash examples/nico-netris/build-arm64.sh
```

This builds compute and DPU blank targets, the NFS image, the compute OS with
NFS client packages, and the BMC image. Compute OS construction starts from
Ubuntu because the completed tenant image intentionally uses NICo's FMDS
datasource and cannot consume the build config drive as a child image.
The BMC recipe resolves its existing library parent; record the resulting
layer chain for provenance. Parent images are never rebuilt implicitly.

An existing qualified DPU OS can be reused with `vm image tag SOURCE_HASH
nico-netris/dpu-os`. The NICo lab recipe requires `library/nico-dpf-arm64:latest` as its explicit
parent. Tagging reuses the same bytes; it is not a new build. The lab layer
packages OS payloads; deployment topology comes from the runtime stack.

## Build the two-system NICo controller

Prepare the native DOCA specification and a topology review snapshot using
Python with PyYAML, from the repository root:

```sh
bash examples/nico-netris/nico-controller/prepare-inputs.sh \
  examples/nico-netris/output/controller-inputs
```

Keep those inputs and the complete checkout on the native ARM64 build host.
With the ARM64 DPU and compute OS images already present, build using
a validated OVS CNI artifact directory containing `cni-image.tar.gz`,
`cni-image.ref`, and `cni-image.id`:

```sh
bash examples/nico-netris/nico-controller/build.sh \
  /absolute/path/controller-inputs /absolute/path/cni-artifacts
```

The builder uses 16 vCPUs and 32 GiB RAM and requires 36 GiB available host RAM.
It stages the exported OS images, native specification, CNI archive, and Go
source into `library/nico/lab-arm64/build/inputs/` before cache lookup. Helpers
compile inside the image; the two-system inventory is supplied by `vm.yaml`
at runtime. Service routes still need the Netris integration before deployment.

## Qualify the emulated components

For the Arista alternative, [package a user-supplied vEOS disk](veos-disk/README.md).
Vendor media stays in an ignored input directory; the build fails clearly when
the disk is missing. Netris enrollment remains a separate qualification step.

See [SONiC emulation](tests/sonic-emulation/README.md) for packaging and boot
qualification, and [Netris bootstrap qualification](tests/netris-bootstrap/README.md)
for the controller image, runtime installation, and TCG probe adjustments.
The community SONiC probe does not replace Dell media qualification.

## Configure and test NFS

The deployed tenant workflow is checked by [tenant NFS qualification](tests/tenant-nfs/README.md).

The NFS image's SSH readiness reports installed capability. The server stays
masked and exports nothing until explicitly configured. Attach a persistent
volume and provision an ext4 filesystem and tenant addressing inside the guest.
The configurator never formats disks:

```sh
sudo vm-nfs-configure --uuid DATA_FILESYSTEM_UUID \
  --address STORAGE_TENANT_IP --client '*'
```

Use `*` for VPC isolation tests so NFS subnet filtering cannot mask network isolation failures. Root squashing remains enabled. Explicit client CIDRs are still supported. The UUID must identify a
non-root ext4 filesystem. Configure common user/group ownership of
`/srv/nfs/vpc` separately. The service binds to the specified IPv4 address and
requires the data mount; stopping the mount stops the server. Persist tenant
addressing through the deployment's network configuration before relying on
restart recovery.

Run the focused storage test after building:

```sh
bash examples/nico-netris/tests/images/run.sh
```

It creates two temporary NFS-capable guests and a disposable data volume,
checks real NFSv4 traffic, root squash, repeated configuration, restart
persistence, and mount-loss behavior, then removes its VMs and volume even on
failure. The test uses a plain client guest because the compute image requires
NICo provisioning. It does not establish SONiC, DPU, or VPC interoperability.

### Second storage node and VPC isolation

The root stack includes `nico-netris-demo-storage-2`, with its own 32 GiB
`nfs-data-2` volume and a separate `storage-2` network on ToR2 swp3
(`swp3` on the experimental ARM switch). Both storage guests have only their
data NIC; compute hosts retain only their native mlx5 attachment.

The default tenant-flow test still attaches storage 1 to tenant 1 and tests
that tenant 2 cannot reach it. To extend an existing deployment:

1. Initialize storage 2's new data volume and configure its persistent data
   address, for example `198.18.250.20/24` via `198.18.250.1`, MTU 9000.
2. Register storage 2 as a dedicated Netris server and link its port to the
   actual ToR2 swp3 inventory port. Attach it to the second tenant's
   existing Server Cluster using the same NFS template. Verify the returned
   VPC/VNet IDs and VLAN configuration; do not assume tenant ordinal equals VPC ID.
3. Configure **both** NFS exports with `--client '*'`, retaining root squashing.
   Keep their volumes and physical links separate.
4. From each compute host, mount/write/fsync/read its own server. Cross-tenant
   TCP 2049 connections and NFS mounts must fail while each host can still
   reach its DPU gateway. Repeat both successful accesses afterward.

Spark5 qualification used storage addresses `198.18.250.10` and
`198.18.250.20` in separate VPCs. Tenant 2/compute host 2 used Server Cluster 2,
Netris VPC ID 3, VNI 8. Both exports allowed all clients; both own-VPC NFS
paths passed, both cross-VPC TCP/mount attempts failed, and both paths passed
9000-byte IP packets. This runtime qualification used the experimental ARM
switches; it does not change this branch's switch image selection.

## Local regression checks

```sh
just check-examples nico-netris/demo
just test-examples nico-netris/demo
```

These checks use fixtures and do not start VMs or access a license. Live image,
controller, switch, and tenant qualification remains explicitly invoked through
the individual workflows. Earlier Spark results describe the original MR;
they do not qualify fresh images built from this refactored layout.

The cached Netris image configures its final management addresses before bootstrap
and before K3s starts on subsequent boots. K3s uses `192.168.50.2` explicitly for
its node and advertised API address. ToR management uses `192.168.50.3` and
`192.168.50.4`; all three addresses lie inside NICo's first-five-address
reservation. Fabric loopbacks remain on `10.78.255.0/24`. The test
runner checks this image-owned setup without reconfiguring networking or
restarting bootstrap. Rebuild the Netris image to use this startup contract.
Bootstrap attempts retain separate root-only `install.*.log` files under
`/var/lib/netris-bootstrap`; `install.log` points to the latest attempt.

## Runtime demo steps

Use the [numbered setup scripts](scripts/README.md) for the service uplink,
storage registration, persistent NFS setup and tenant allocation flow.
