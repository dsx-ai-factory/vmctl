<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Live deployment work — 2026-10-15

No further image builds. Qualify existing candidate and repair the running lab; port proven changes into scripts afterward. NICo retains DPU ownership.

## ToR1 service prefix list

Observed: service BGP peer 10.125.0.2 is established in Vrf_1, but its
`peer3_in` route map matches missing list `peer3-in-pfxlist`. The generated
`peer3-prefix-list-in` is deny-all. Both API prefix-list and paired custom
route-map probes failed to produce accepting switch configuration.

Live action: create `peer3-in-pfxlist` with permits for /32s only within
192.168.51.200–192.168.51.230, the two observed MetalLB pools. Refresh inbound
BGP routes. Do not save startup configuration yet. Before-state is retained
privately in the controller at
`/var/lib/netris-enrollment/live-fixes/service-prefix-before.txt`.

Verification pending: accepted route count, exact PXE VIP route, and persistence
across Netris agent reconciliation. Rollback: remove only the newly created
`peer3-in-pfxlist`, then refresh inbound routes. This is a live switch workaround,
not yet represented by Netris intent or the example scripts.

## ToR1 DPU adjacencies and provisioning route targets

Observed HBN: DPU1 ASN 4268060458, router ID 10.120.0.241; DPU2 ASN
4268060462, router ID 10.120.0.245. Both already configure unnumbered external
BGP on p0_if/p1_if with IPv4 and EVPN. Admin VRF VNI 61325 exports
4266030000:50400 and imports service RT 4266030000:50100.

Live action: ToR1 Ethernet1/2 to DPU1 and Ethernet3/4 to DPU2 become routed
ports with IPv6 enabled; peer group NICO enables IPv4 with IPv6 next-hop
origination and EVPN with extended communities. Keep existing NICo/HBN config.
ToR1 Vrf_1 imports admin RT 4266030000:50400 and exports service RT
4266030000:50100 in addition to existing 0:4. Before-state and exact commands
are private files under the controller's `live-fixes` directory.

Rollback removes only the four new interface neighbors, the NICO peer group,
and the two added route targets, then restores Ethernet1–4 to the saved
bootstrap Layer-2 configuration. Do not touch Ethernet5/6 or NICo's DPU state.
Convergence and persistence across the Netris agent remain to be checked.

EOS invocation note: send multiline CLI through base64-decoded stdin to
`Cli -p 15` inside a single SSH `bash` command. Embedded literal newlines in
`bash ... -c` were split by the EOS SSH CLI before reaching Bash. The successful privileged
route-refresh syntax is `clear ip bgp 10.125.0.2 soft in vrf Vrf_1`.

Verification: all four DPU sessions established for IPv4 and EVPN; each
received/accepted one underlay route and eleven EVPN routes. The existing
inter-ToR session stayed established. ToR1 Vrf_1 installed 192.168.49.5/32
via VTEP 10.120.0.245 and 192.168.49.6/32 via 10.120.0.241, both with
remote VNI 61325 and DPU router MACs. IPv6 warnings during the rapid interface
mode transition were transient; actual adjacencies established afterward.
The MetalLB peer still reported ten received and zero accepted prefixes
after a soft inbound refresh; service-path diagnosis continues.

## Preserve configuration through Netris reconciliation

The running `netris-sw.service` removed both the manual prefix list and the
four DPU adjacencies. Their initial successful convergence therefore did not
prove durable configuration. A binary string search found no `netris-snippets`
reference in the installed agent; this is only a capability hint, not a
functional test.

Staging the tested fragment as
`/mnt/flash/netris-snippets/50-nico-admin.conf` on ToR1 follows the current
Netris documentation. Observe subsequent agent runs to establish whether this
installed version includes it. The file contains only the service-prefix
permits, four DPU-facing routed ports, NICO peer group/neighbors, and the
admin/service route targets; no credentials. Remove this file to roll back
snippet intent. Source copy is `/tmp/50-nico-admin.conf` in the local session.
Reference: https://docs.netris.io/en/latest/custom-configuration-snippets.html

Snippet capability result: installed package is
`netris-arista-sw-4.6.0.020-1.el9.x86_64`. The staged snippet SHA-256 is
`8df98310c64c4824046f5eea4ff056bbcdd19f12455bf6984c54dd2353da6432`; it remained
on flash but was ignored by subsequent reconciliation. Netris 4.15 release
notes explicitly introduce Arista configuration snippets:
https://docs.netris.io/en/latest/release-notes/4.15.0.html

User explicitly authorized installing the new agent directly onto these ToRs.
Stage the already-cached `vxpd-arista-4.18.0.003.rpm`, SHA-256
`0f934dc277a8bc66df93a6cf39b3cb0c2f111cc4463ffb6bbd8d910333ea1c8c`, entirely
within spark5. Upgrade ToR1 first through EOS extensions. Preserve the 4.6
package and private config/enrollment backup at
`/mnt/flash/nico-agent-backup-4.6`. Check enrollment state remains unchanged.
Defer changing boot-extension selection until live reconciliation succeeds.
ToR2 remains the unchanged control until ToR1 passes.

Version boundary: the agents still connect to the existing 4.6 controller;
the 4.18 controller is a running candidate undergoing startup qualification.
Cross-version agent operation is an experiment, not an established compatibility
claim. Roll back the extension if it cannot reconcile against this controller.

Live 4.18 agent result (2026-10-15, approximately 15:10 UTC): ToR1 extension
upgrade succeeded, `netris-sw.service` is active, and enrollment state matched
the private pre-upgrade backup. The generated `/mnt/flash/new_config.conf` now
contains the NICo snippet, including the prefix-list, NICO neighbors and RTs.
All four DPU IPv4 and EVPN sessions remained Established at the subsequent
check (over three minutes uptime); the service peer accepted all 10 received
VIP routes, versus zero with the previous agent. The boot VIP
`192.168.51.201/32` routes via `10.125.0.2` on Ethernet6. The return route to
`192.168.49.6/32` uses VTEP `10.120.0.241`, VNI 61325. This demonstrates snippet
reconciliation with the existing controller; it does not yet prove HTTP boot
or tenant NFS. ToR1 boot-extension persistence and ToR2 upgrade are in progress.

Both ToRs completed the direct extension upgrade to
`netris-arista-sw-4.18.0.003-1.el9.x86_64`. Both services are active, enrollment
files match their private backups, and `show extensions` reports the new RPM
A,I,B (available, installed, boot); the retained 4.6 RPM is available only.
ToR2's inter-switch IPv4 and EVPN sessions stayed Established, accepting five
underlay routes and 58 EVPN routes at verification. No images were rebuilt.

HTTP scope: ToR1's `ns-Vrf_1` and the NICo controller each downloaded the
381,440-byte iPXE EFI file from `192.168.51.201:8080` with HTTP 200. Both HBN
admin VRFs receive the service route, but DPU-originated curl timed out; its
source address/return routing must be distinguished from host forwarding.

Host1 was force-restarted through installed `vm`, then lacked network boot
entries. PCI still showed 15b3:a2dc. Through `vm machine console`, UEFI
`connect -r` loaded the NIC driver; entering Boot Manager after `exit` exposed
PXE and HTTP entries. A warm reset alone did not recover boot entries. Selected
HTTPv4 manually; DHCP returned 192.168.49.6 and the expected iPXE URL, but no
completed boot yet. A header-only controller-side packet observation showed an
HTTP response segment toward this host. Do not claim end-to-end provisioning or
NFS success. Console input required paced characters to avoid reordered input.

Follow-up qualification: HBN `ip route get ... vrf vpc_61325` selected
`src 127.0.0.1` for the unsourced local curl. Therefore its timeout is not
evidence that host forwarding fails. All inspected HBN p0/p1, host representor
and VXLAN interfaces have MTU 9216. Actual host HTTP boot reports server
response timeout; controller capture shows repeated 1410-byte TCP response
segments for the same connection without acknowledgements in that observation
window. The next investigation should trace that response through ToR and DPU
and verify a fresh TCP exchange; the loss location is not established yet.

The 4.18 controller candidate remains in startup qualification, separate from
the running 4.6 controller serving both upgraded agents. MariaDB is Ready and
multiple SQL initialization Jobs have completed; backend/API readiness is not
yet established. The qualification runner retains ownership of candidate
cleanup. No controller cutover or license migration was performed here.

NFS bring-up (2026-10-15, 15:30–15:41 UTC): registered storage server ID 8,
NIC eth1 ID 39, link 1692 to ToR2 Ethernet2 ID 18. Server Cluster 2
`nico-netris-nfs`, template 2, allocated VPC 3 / L3 VNI 3 and VNet 2 / VLAN 2 /
L2 VNI 7, gateway 198.18.250.1/24. Agent reconciliation took several minutes.
ToR2 subsequently pinged storage and connected to TCP 2049 successfully.

Storage now has 198.18.250.10/24 on enp0s3 via
`/etc/systemd/network/05-nico-nfs.network`. Existing ext4 UUID
fe85be93-bdca-43d2-bfab-3b923450f89f is mounted at /srv/nfs/vpc; NFSv4 service
is enabled, bound to the storage IP, with root squashing. The qualification
directory is owned by UID/GID 1000 with mode 0770. Initial planned export
198.18.251.0/24 was replaced with 10.123.0.0/29 after NICo rejected a VPC prefix
outside its configured site fabric prefixes. No disk was reformatted.

NICo explicit VNI pool gained only value 3 (nonautomatic), temporary admin
Job/Secret/ConfigMap removed. NICo NFS VPC
983f00fc-af84-44a7-914c-137f8cad70e3 reached Ready with requested/active VNI 3.
Netris ToR2 snippet `/mnt/flash/netris-snippets/60-nico-nfs.conf` adds import
and export RT 4266030000:3 to Vrf_3; SHA256
c41bd267ab9a802c7956734576397af058d3953b8b9260f8716a059200793568.
NICo prefix 95075a2d-cc1b-4fe7-83bc-123db35231ee uses existing tenant block
394431e9-3b34-435c-a71e-c0678fe16f11, 10.123.0.0/29; reached Ready.
The rejected address-plan provider block
0b1aa1be-f9dc-4da9-a744-4ca38799ddbe and its unused allocation were deleted;
nfs-nico-state.json records discardedAddressPlanCleaned=true.

NICo REST authentication stalled because postgres/postgres-0 was repeatedly
killed by its one-second liveness exec probe. Events confirmed timeout.
Live StatefulSet patch preserved pg_isready, increased readiness/liveness
timeouts to 10 seconds, added a 600-second startup budget, and changed CPU
limit 500m to 2 and memory 512Mi to 1Gi. Rollout succeeded and API tokens
worked again. Private pre-change manifest is
/var/tmp/nico-postgres-before-probe-fix.json inside NICo controller.

A fresh host2 boot capture proves responses arrive at HBN in VXLAN VNI 61325,
decapsulate, and leave pf0hpf_if toward the host. Host then stops responding.
Packets include coalesced 2820-byte TCP payloads. A controller return-route
MTU 1200 experiment did not recover boot and was reverted to the original
static route. DPU2 host-facing TSO/GSO/TX checksum offloads were disabled as
a reversible experiment; these three were previously on. Boot still failed,
so all three were re-enabled. DPU2 was subsequently restarted through vm;
restart completed, but the first post-restart check found no zebra/bgpd yet.
No change to NICo ownership or DPU routing was made.

4.18 controller candidate qualification failed startup (MongoDB still unready;
backend init incomplete). The runner retained its private bootstrap log on
spark5 and removed the disposable VM/network. Both ToRs continue using the
licensed 4.6 controller with their 4.18 agents. No image rebuild started.

Device package verification: both devices use cached mlx5-direct package
sha256:cc658b4074de8274de0c1587611746d736ecb875a97c9da5a2038dd9847dee1d,
version 0.0.0-dev, ABI 2. This is the only mlx5 package in spark5’s cache.
All 454 device files in the current deployment checkout match their copies
in source-98cf4308, the recorded build source directory. Other staged source
snapshots also match the checkout. This verifies local source agreement, not
upstream release currency or reproducibility of the existing binary. No build
or Git operation was performed. NICo OS nico-local-ubuntu is Ready, but its
machine inventory is still empty; actual compute NFS qualification remains pending.

Host2 netboot re-armed through its own BMC Redfish Systems/1: PATCH Boot
BootSourceOverrideEnabled=Once, BootSourceOverrideTarget=Pxe,
BootSourceOverrideMode=UEFI. GET confirmed all values, then
ComputerSystem.Reset ForceRestart returned HTTP 200. Host serial log now
shows Start PXE over IPv4 instead of dropping directly into the EFI shell.
This confirms the override affected boot selection; boot completion remains
unverified. Serial console reattached after reset disconnected it.

Further host2 boot diagnosis: Redfish one-time UEFI PXE override reliably
re-arms netboot, but HTTP download still stalls. A temporary OVS mirror of
br-vpc hostpf0 (nfs-boot-mon, subsequently removed) captured HTTP 200 headers
and host ACKs, followed at 16:05:31 UTC by 2874-byte Ethernet frames carrying
2820-byte TCP payloads. Host ACKs stopped at sequence 429; subsequent 1410-byte
retransmissions were also not ACKed. This localizes the fault beyond the HBN
interface, but preboot queue fault confirmation is pending.

ToR1 et1/et2/et3/et4/et6 GRO/GSO disabled as a live experiment; original feature
state saved under /mnt/flash/nico-agent-backup-4.6/offload-*-before.txt. Those
changes did not eliminate coalesced packets at hostpf0. DPU2 pf0hpf_if TSO/GSO
experiment reverted before the diagnostic restart. Check vmnicet* and service
VRF interfaces next; avoid treating a capture of a large software packet as
proof of the origin of coalescing.

Enabled mlx5nic-2 parameters profiling=true and log_level=error using a live
vm-device-diagnostics.yaml beside the original deployed manifest. All device
build references were pinned to their existing cached OCI digests to prohibit
builds; nothing was published or pulled. vm stack up --force completed and
restarted both host/DPU pairs, retaining disks. Package digest cc658b40... is
unchanged. Device2 host and DPU profiling endpoints are reported in their
runtime logs; ports change on restart. Host/DPU trace files are under
/tmp/mlx5-trace/<pid>/ on spark5. HBN recovery and a traced Redfish boot retry
are supervised by vm-netris-traced-netboot. NFS client qualification is still
pending compute discovery; do not claim tenant NFS success.

Post-diagnostics restart: SFC OpenFlow handshake timed out in five seconds,
blocking HBN init. Existing OVS restart procedure recovered DPU1. DPU2 OVS
segfaulted during SF reconciliation (systemd recorded status=11/SEGV at
16:14:11 UTC); its recovery loop timed out. At the user's direction DPU2 was
rebooted again through vm restart --force at approximately 16:16 UTC, retaining
profiling and error tracing. Fresh monitor vm-netris-traced-netboot-reboot2
waits for both BGP links, then applies the verified Redfish netboot sequence.
ToR underlying vmnicet3/4/6 and fabric/cpu/vxlan still have GRO enabled;
ns-Vrf_1 also contains its own et6 interface. A reversible broader ToR GRO
experiment is prepared but NOT yet applied, pending traced reproduction.

CONFIRMED preboot fault, 2026-10-15 16:24:11 UTC: host2 trace reports
reason=invalid-rx-wqe, key=0x100, capacity=2048, frame_length=2874. The
oversized received frame faults the whole preboot queue, explaining why
subsequent normal-sized retransmissions also fail. Evidence retained on
spark5 at netris-418-inputs/device-diagnostics/preboot-2874-into-2048.log.
This confirms the device-side failure condition; it does not yet establish
which interface coalesced the segments. Broader ToR1 GRO disable is now
being tested across root and ns-Vrf_1 interfaces with original settings
saved under /mnt/flash/nico-agent-backup-4.6/gro-ingress/.
DPU2 recovered after the second reboot; normal IPv6 router solicitations
on p0_if/p1_if prompted router advertisements and both BGP links established.

Broader ToR1 GRO disable completed across root and ns-Vrf_1 interfaces.
After the next Redfish reset, host2 downloaded all 381440 bytes of iPXE,
entered NICo iPXE, obtained its boot script, and began downloading scout.efi.
The current host trace (PID 1530689) has no preboot fault. This is the first
successful passage beyond the previously reproducible UEFI RX queue fault.
Keep the broader workaround for qualification; the minimal interface set
and durable configuration still need investigation. DPU1 also has both
IPv4 BGP peers Established, so its host is being rearmed for discovery.

GRO experiment scope (ToR1 only; no MTU changes): initial et1/et2/et3/et4/et6
GRO and GSO disable was insufficient. The successful broader attempt then
turned GRO off on root vmnicet1..6, cpu, fabric, fabric1..3, mirror0..3, et5,
arpsnoop, arpinject, fwd0, vxlan and vlan4092; and on ns-Vrf_1 fwd0/vlan4098.
ns-Vrf_1 et6 already reported GRO off. These are live ethtool settings, not
persistent EOS configuration. Original settings are backed up on the switch;
do not claim the entire interface set is necessary. Avoid narrowing it while
the hosts are downloading Scout. Host1 subsequently also downloaded iPXE and
requested Scout successfully. Scout artifact content-length is 228930560 bytes.

Qualification distinction: current progress proves HTTP boot can pass the
oversized-frame failure with the live workaround. It does not yet prove Scout
registration, tenant OS installation, or tenant NFS read/write. The last NFS
export readback remains 10.123.0.0/29(rw,sync,root_squash,no_subtree_check).

Download performance while both Scouts run, approximately 16:48 UTC:
PXE server `ss -tin` reports RTT ~2.8 s, MSS1398, advertised receive window
2097152 bytes, and retransmissions on both streams. Do not attribute this to
a small iPXE receive window. NICo-controller pings to the directly connected
ToR1 service gateway 10.125.0.1 measured 2561..3193 ms (3/3 responses), versus
2308..3064 ms to host2 and 2286..2775 ms to host1. This strongly localizes much
of the latency to the controller/service-ToR path, before DPU/host traversal;
it does not alone separate switch emulation from link scheduling/queueing.
Both x86 EOS VM processes consume ~230..240% CPU on ARM spark5. Keep successful
boots running; assess Linux throughput after Scout rather than rebuilding.

Deployed tenant OS HEAD readback: 2815492096 bytes (2.82 GB / 2.62 GiB),
image SHA 3ae2e2f855ee1c07b0c431ce1fdffead60626e4d38d9735b508055e55f550123.
Scout is 228930560 bytes (218 MiB). Around 17:04 UTC, aggregate per-connection
bytes_acked/busy showed ~78..87 kB/s; extrapolating unchanged throughput gives
roughly 9..10 hours per tenant OS download. This is an estimate, not a Linux
throughput measurement. Stopped vm-netris-discover-allocate before discovery
(no instances created); retain ongoing Scout boots and measure a bounded
HTTP range transfer from Scout/Linux before launching full tenant installs.

Correction after host2 booted Linux: scout.efi is only the 228930560-byte
loader. Its rc.local then fetches scout.squashfs, HEAD size 1104408576 bytes
(1.10 GB / 1.03 GiB). Full Scout transfer totals 1333339136 bytes, excluding
iPXE. Initial Linux rootfs stream averaged 15407579 bytes ACKed /171.137 s,
about 90 kB/s, with RTT1.06 s and retransmissions. Linux has not removed the
fabric bottleneck; rootfs alone projects ~3.4 hours at that rate. vm shell
cannot connect to port22/vsock in this loader stage. Tenant installation
remains paused. The old progress monitor exited after an SSH255 transport
error; replaced with vm-netris-boot-stages, which reports transport failures
and retries. Host2 kernel boot/network-configuration success is not yet full
Scout startup or registration.

Temporary admin boot workaround authorized by user: created deployed
vm-temporary-admin.yaml from vm-device-diagnostics.yaml, retaining all cached
image/device pins. Only compute host NIC lists changed: network admin, MACs
02:00:00:01:aa:02 and 02:00:00:02:aa:02. Added relay static leases .105/.106 in
192.168.49.0/24; original relay Deployment is saved privately inside the NICo
controller at /var/tmp/nico-relay-before-temp-admin.json. Relay rollout passed.
Stack validation and up --force passed; only both compute hosts restarted,
DPU2 PID1521831 and DPU1 PID1510989 remained unchanged. Both hosts then received
verified Redfish Once/Pxe/UEFI + ForceRestart (all HTTP200). Qualification of
fast boot and host identity is pending. Remove these admin NICs and added
leases before claiming tenant NFS has no management-network alternate path.

Initial direct PXE attempt timed out because the managed admin bridge contained
only the two newly attached hosts, not the pre-existing controller attachment.
Read-only bridge inspection confirmed two TAP ports; `vm network reconcile
--machine nico-netris-demo-nico` reported this runtime needs stop/start.
A graceful `vm restart nico-netris-demo-nico` completed, preserving disks and
bringing the controller TAP into the bridge (three ports). Controller fabric
address/routes are persisted in 05-vm-nico-fabric.network.d; startup and Vault
unseal units were enabled. Waiting for core API, DHCP, relay and PXE readiness
before rearming both hosts. No images or devices were rebuilt.

Direct boot follow-ups: PXE deployment originally had only vm-oob attached.
Added temporary vm-admin interface 192.168.49.231/24; prior Deployment saved
privately at /var/tmp/nico-pxe-before-temp-admin.json. TFTP then worked.
NICo boot API identifies clients by registered source IP, so .105/.106 were
rejected. Replaced relay host lease list with only temporary MAC mappings:
02:00:00:01:aa:02=192.168.49.6,02:00:00:02:aa:02=192.168.49.5. Original relay
config remains backed up. Controller runtime /32 routes for .5/.6 were replaced
with scope-link routes via nico-vm-admin; rollback restores via10.125.0.1 on
nico-vm-fabric. No routes or DPU ownership records were changed on the DPUs.

Scout EFI then downloaded in seconds, but the normal core-generated kernel
command line still selected the original DPU PF MAC, causing rootfs DNS failure
with the temporary return routes. Used supported nico-admin-cli boot-override
set --custom-pxe for interface IDs 656963dc-9820-4c70-8980-0a9e7aeec3b2 (host1)
and a322f174-5082-4d4f-9589-0e5e2fd41027 (host2). Custom scripts preserve normal
Scout URL, machine_id and service URLs, changing only boot mac= to the matching
temporary admin MAC. Temporary admin job/cert Secret/script ConfigMap were
removed after the successful API operation. Both hosts are being rearmed.
These overrides are temporary and must not override later tenant installation.

Temporary admin boot succeeded after adding explicit kernel network setup:
`ifname=bootadmin:02:00:00:0N:aa:02 ip=:::::bootadmin:dhcp` alongside the matching
`mac=`. The embedded Scout DHCP configuration matches only the original PFs;
changing `mac=` alone is insufficient. Both hosts fetched the complete 1.10 GB
Scout rootfs in seconds, registered, and reached core lifecycle Ready. User
waived throughput benchmarking; proceeding directly to tenant installation.

At 2026-10-15 17:45 UTC, standard REST instance creation succeeded for both:
- host1: 828c23fc-5397-44be-90b8-e32b1f7cc5b3,
  machine fm100hsncqc4717s5j3hknpl7qav7emj4ssokkuggdpjvufh18hsoajs02g
- host2: 0977f67e-7c8a-403e-be5b-42d681850897,
  machine fm100hsf3f24c5153ngsbrhapeq41hvne28d7n2h12dnpab5bgr7e5u9kf0
Both use VPC 983f00fc-af84-44a7-914c-137f8cad70e3 (VNI 3), physical interfaces
on prefix 95075a2d-cc1b-4fe7-83bc-123db35231ee (10.123.0.0/29), and existing
OS b876a006-ad75-497a-a376-6848832ed957. Installation/NFS qualification pending.

Both DPU agents applied instance configuration and reported healthy. A brief
WaitingForNetworkConfig/HealthProbeAlert state cleared without intervention;
both progressed to Assigned/Ready. DPU1 host PF is now in vpc_3, both uplink
BGP sessions Established, nl2doca running. REST status lags core inventory.

The Scout boot override takes precedence over normal tenant imager selection.
Replaced it temporarily with the existing aarch64/qcow-imager.efi, preserving
NICo-selected OS URL/SHA, image_disk=/dev/sda (shim maps to /dev/vda), and
rootfs_label=cloudimg-rootfs. Added the same bootadmin ifname/ip kernel options
and tenant cloud-init URL. No new artifact was built or transferred. Both
hosts entered disk-imaging.service at 17:50 UTC and began writing the verified
2.82 GB tenant image at 17:51:13 UTC. After both installer kernels were running,
changed the temporary PXE overrides to `#!ipxe\nexit\n` to prevent reinstall
loops. The normal instance one-shot provisioning flag still needs clearing
through an ordinary NICo instance reboot before removing these exit overrides.

2026-10-15 17:55 UTC: first real tenant NFS qualification PASSED on both hosts.
Installed image verification completed and both booted Ubuntu. NICo assigned
host1 10.123.0.1/31 via 10.123.0.0; host2 10.123.0.3/31 via 10.123.0.2.
The temporary admin NIC's DHCP default route metric 100 outranked tenant 600,
so cloud-init initially timed out trying FMDS through the admin gateway.
Added /32 routes for 169.254.169.254 and 198.18.250.10 through each DPU gateway,
with explicit tenant preferred source. Persisted these under
/etc/systemd/network/05-nico-local-admin.network.d/60-nfs-qualification.conf.
FMDS returned ASNs 4268060458/4268060462; tenant BGP helper then succeeded.

Both mounted 198.18.250.10:/srv/nfs/vpc at
/mnt/nico-netris-nfs-qualification using NFSv4.2 TCP, hard,nosuid,nodev.
The route and NFS clientaddr were 10.123.0.1 / 10.123.0.3 on ens19np0.
Root writes into the UID1000-only qualification directory were denied on both.
UID1000 writes/fsync/readback and cross-host reads passed for both 122880-byte
files: host-1.dat SHA256 bd3a3e41a544d4ecdad88a8c4f1fb1650acb94ce5e9ed0c7644c063d0096dfb7;
host-2.dat SHA256 945a67dc4c62a40cb4632fcaa581f8ab8df87106da2bc62eebaa551878b0ecd1.
Persisted mounts in fstab with _netdev,nofail and ordering after the tenant BGP
service. Cloud-init clean requested to retry FMDS after the corrected routes.
Normal NICo instance reboots and clearing temporary boot overrides are underway.
Admin NICs remain attached for the authorized boot workaround; NFS uses DPU
routes. Do not claim physical management-network isolation merely from that.

Final post-reboot qualification (2026-10-15 approximately 18:02 UTC): PASSED.
Normal NICo instance reboot calls cleared one-shot install flags; both custom
boot overrides were cleared through the admin API. Firmware subsequently tried
IPv6/HTTP network fallback after exiting PXE. Used verified Redfish
Once/Hdd/UEFI + ForceRestart on both hosts to select installed disks directly;
all PATCH/GET/POST operations returned HTTP200. This firmware fallback delay
remains a workflow issue to bring back into configuration/scripts.

Both hosts booted their installed OS, recovered tenant BGP and the fstab NFS
mounts. Cloud-init completed in ~18 seconds using DataSourceEc2, with no fatal
errors; recoverable warnings remain for absent metadata network key and the
phone-home tries value. No image rebuild is needed for the working demo.

For each host, disabled enp0s3 (temporary admin NIC), reran UID1000 writes,
fsync/readback, root_squash enforcement, and reads of both hosts' files, then
restored the admin NIC in a finally block. Both complete tests passed. During
this test the only default route on host1 was via 10.123.0.0/ens19np0, with
explicit metadata/NFS routes using source 10.123.0.1; host2 used 10.123.0.3.
This proves the tested NFS operations do not depend on the host admin NIC.
NICs remain attached and restored for temporary operational access/boot.

Evidence logs on development workstation:
/home/awrenn/.local/state/codex-tmux/vm-netris-nfs-no-admin1.log
/home/awrenn/.local/state/codex-tmux/vm-netris-nfs-no-admin2.log
Earlier initial mount/write and cross-read logs share the vm-netris-nfs prefix.
NFS is left mounted on both hosts at /mnt/nico-netris-nfs-qualification.
User waived throughput benchmarking. No builds, image transfers, Git commands,
or hardware-backed secret operations were performed in this continuation.

Final NICo REST readback confirms both nico-netris-demo-instance-1 and
nico-netris-demo-instance-2 are Ready (Instance is ready for use). Two interim
status reads hit transient token-acquisition failures; direct token endpoint
and the unchanged token helper then passed, and final instance reads succeeded.
All temporary admin Kubernetes jobs/secrets/configmaps were removed, and finite
qualification tmux sessions were cleaned while retaining evidence logs.

### Host 2 tenant recovery, 2026-10-15 20:30 UTC

Host 2 was found in Scout with a replacement instance
`58975571-ca53-4864-b2a2-5f0c06d6e3e0` (`nico-netris-demo-instance-2-isolated`),
assigned `10.123.0.9/31` through DPU gateway `10.123.0.8`. This differs from
its earlier NFS qualification assignment; preserve the current isolation setup.
Redfish one-time `Hdd` boot recovered the existing Ubuntu 26.04.1 installation.
Its saved metadata/NFS routes still referenced `10.123.0.3` via `10.123.0.2`.
Updated `/etc/systemd/network/05-nico-local-admin.network.d/60-nfs-qualification.conf`
and live routes to source `.9` via `.8`, cleaned cloud-init state, and repeated
the one-time disk boot. Guest shell works, cloud-init uses DataSourceEc2 with
the current instance ID and no fatal errors, and tenant BGP is established
(local ASN 64512, DPU ASN 4268060462). No failed systemd units were reported.
The admin NIC remains attached. No images were built or transferred.
NFS TCP probe to `198.18.250.10:2049` returns `No route to host` from this
isolated assignment; the prior shared-VPC NFS qualification does not establish
access from this VPC. REST still reported Provisioning at the initial post-boot
check, despite the functioning tenant guest. One-time Hdd is a recovery action,
not a persistent boot-order fix.

Follow-up: NICo recorded both `Ready` and `BootCompleted` for the isolated
host-2 instance at 2026-10-15 20:32:43 UTC. Subsequent REST reads confirm Ready;
the tenant BGP session remained established for more than five minutes. No
additional controller change was required after restoring metadata access and
rebooting the tenant. NFS unreachability is the intended negative isolation
result, not an outstanding connectivity defect; retain that isolation.

## Spark4 fresh rebuild and boot-license blocker (2026-10-15)

Spark5 was left intact. All parent and example images, mlx5/reset device
packages, and the iPXE ROM were rebuilt on spark4; built images were not
transferred from another host. The source baseline was
`47a041716d78b789e4e39f6824a3ce5ddf7e3c87`, plus the local Netris cold-start fixes
documented in `tests/netris-offline/README.md`. No Git operations were performed
for this rebuild.

The corrected Netris 4.18 candidate passed disconnected acceptance at 12 GiB and
eight emulated vCPUs, followed by five minutes with all 31 running pods ready
and no replacements or new restarts. Its disposable VM/network were removed.
The deployment tag selects the exact qualified image:
`sha256:77ee0d97b521f53f3d34c249fc837f97d501d46cc7fbd8518a911e016fc983e9`.
Fresh NICo controller:
`sha256:5a175314a1803e55c60920db4e5ba1656182b5895f66e3e148d79b1b6e14b684`.
Fresh cached BMC:
`sha256:a3d0d199a8c496c4021bab637202e2cb04a74a19420674ff6736b98341421460`.
The complete image/layer and source-hash manifest is retained on spark4 at
`/home/dt-admin/nico-netris-spark4-47a04171/logs/deployment-image-manifest.json`.

Full-stack creation was attempted with the existing `vm.yaml` and the runtime
`NETRIS_LICENSE_KEY` supplied privately through a pipe. The license contains
three lines. The installed matching vm client/daemon rejected it before any
VM started: `guest environment value contains unsupported characters`, naming
`NETRIS_LICENSE_KEY` and the forbidden NUL/carriage-return/newline characters.
The source validation is in `internal/guestenv/configdrive.go`. The initial
ad-hoc launcher also rejected multiline input; removing that redundant check
exposed the underlying CLI restriction. License bytes were not printed or
included in a build artifact.

After the failed launch, no demo VMs, stacks, volumes, or networks remained;
only the host's preexisting default network remained. The license FIFO was
removed. This is a boot-time credential transport blocker, not a failed Netris
API license validation. Full-stack and tenant NFS acceptance remain untested
on spark4. Resolve multiline guest-environment delivery through the supported
vm workflow before retrying; do not silently flatten or change the license.

The multiline license transport fix is isolated in MR #262
(https://github.com/NVIDIA-dev/vmctl/pull/262), SSH-signed commit
`7503f16e6a00e8d6b424f3d481dfae988ecb7e05`, based directly on main. Its five
files contain no Netris example changes. Actual nested KVM/cloud-init
qualification preserved both literal and host-referenced multiline values
byte-for-byte. The missing passt dependency in the disposable test environment
was installed for this qualification; the inner and outer VMs were removed.

Spark4 now runs `vm 1.0.0-dev.multiline.7503f16e`, built there from that exact
commit. Release verification passed on amd64, and the installed arm64 client
matches the running daemon and passes doctor. The prior executable is retained
at `/home/dt-admin/vm-multiline-7503f16e/vm-before-multiline`. Spark5 was not
modified. This removes the newline validation blocker; the full Netris stack
has not yet been relaunched with the license following this CLI upgrade.

Spark4 rollout resumed with the multiline-capable CLI. Full host setup was
also required: passt was initially denied creation of its log by AppArmor;
applying host setup and reloading its profile resolved this. Host setup
replaced the executable inode, so `vm setup` was rerun to make the daemon match
the installed client. DPU startup then required the new CLI's managed native
QEMU runtime (`c0fe3fb6de2229b1443873ebbc777993f30b3ef541d45d8f564748f9e9643a75`).
`vm host setup --apply --native-devices --user-id 1000` installed its missing
build dependencies and built that runtime; no VM images were rebuilt.

All thirteen deployment VMs started. The Netris guest received the boot license
as 729 characters across three lines without escaping or flattening; API
activation remains gated on controller initialization. NICo first boot and
its authenticated API passed, and both expected machines were registered for
NICo-owned DPF provisioning. The new blank 32 GiB task-owned data volume was
verified separate from the root filesystem and initialized as ext4 UUID
`5f7d778e-e3bc-4f06-9267-3811d87a7443`. Storage now has `198.18.250.10/24` on its
verified `52:54:00:6e:01:01` NIC. NFS export activation and tenant qualification
are still pending. Spark5 remains unchanged.

Fresh Spark4 discovery found both DPUDevices Ready and associated both host
BMCs with NICo. DPU provisioning initially stalled before DPU creation because
the HBN and DTS service templates timed out fetching the public NGC Helm index.
Cached the unchanged pinned `doca-hbn:3.4.0` and `doca-telemetry:1.25.5` charts
in the controller registry, then patched all four matching service templates
to its existing trusted `oci://192.168.49.250:32443/nico` endpoint. No VM image
rebuild was needed. Chart archive SHA256 values are respectively
`5f674fa8a713bf8b6915685a008bdbe36d35c19f5391ffad78ecfea948fe5308` and
`fb3737727e48a3ccd9f1c57579a105608eba924a392ef044d9e120e2696e790d`.
This runtime repair needs incorporation into the reproducible cache workflow.
Fresh assigned boot addresses are host 1 `192.168.49.6` and host 2
`192.168.49.5`; use live assignments when configuring temporary admin boot.

The local-chart repair allowed both DPU OS installs to complete. Their reboot
requests ended with both DPU VMs stopped; starting only those two VMs through
`vm start` completed the power cycle. Both DPU agents completed initialization
and their Kubernetes nodes became Ready. Workload creation then exposed missing
external image resolution through the unfinished fabric (including the pause
image). Runtime remediation caches the actual scheduled image references in
NICo’s local registry and configures `/etc/containerd/certs.d` mirrors on each
DPU. This is another reproducibility gap to bring back into the cache workflow.

Netris bootstrap, all 17 SQL initialization jobs, offline acceptance, authenticated
controller APIs, and OOB reachability passed on Spark4. `netris-license.service`
completed successfully: its implementation applies the key and verifies exact
readback through `/api/v2/license`. Thus multiline license delivery at boot is
qualified beyond YAML parsing. Switch enrollment and tenant NFS are still pending.

Spark4 enrollment hit a transient HTTP 502 creating its first IPAM subnet.
Readback showed the parent allocation existed, with no subnets or hardware;
resumed from that verified task-owned allocation. The next attempt registered
ToR1 but the installer rejected the controller-generated management address
`10.78.0.10`. Updated the installer to normalize this exact known address,
the existing hostname, and the vendor placeholder to `netris.nico-netris.test`;
unrelated addresses remain rejected. All eight focused installer tests pass.
Enrollment is resumed with readback checks on existing task-owned resources.

The DPF networking chart also required local caching: `dpu-networking:v26.4.0`,
archive SHA256 `2ebadc697b8c61b36726e58ebd08daf8880f25606ca38d5bfb1c575c9c66c867`.
Updated the DPF operator's existing Helm chart overrides for networking,
monitoring, and serviceSetController. Cached 14 scheduled public image references
(including pinned multi-architecture digests) into the local registry. Both DPUs
then ran Flannel, Multus, IPAM, DNS, OVS CNI, and device plugins. The SFC Argo
application had exhausted five retries while the NetworkAttachmentDefinition
CRD was absent. After verifying that CRD exists, requested a fresh sync of its
unchanged `1.0.0` chart. These are live repairs, not a clean unattended rollout.

### Spark4 qualification continuation (2026-10-16 UTC)

Both Netris 4.18 switch agents enrolled. Controller-driven running ASNs are
4200000111 (ToR1) and 4200000112 (ToR2); ToR2 converged after the initial
300-second poll deadline. OOB and inter-switch physical-link registration passed.
Storage inventory is server 3, linked to ToR2 port 18; Server Cluster template
`nico-netris-nfs` is ID 1. Storage has not yet joined a tenant cluster.

The runtime-only `vm.spark4-admin.yaml` adds temporary admin NICs to both hosts.
The matching PXE overrides preserve NICo identities and bind DHCP to those NICs.
Both hosts booted Scout and established NICo control streams. The temporary
attachment is a boot workaround, not evidence of tenant forwarding or NFS.

After local chart/image cache repairs and service reconciliation, both DPU agents
became Ready without changing readiness probes. NICo applied ASNs 4268060473
(DPU1, router ID 10.120.0.248) and 4268060414 (DPU2, 10.120.0.245).
The Netris service-uplink peer is ID 1, neighbor 10.125.0.2, ASN 64512.
These fresh IDs differ from Spark5 and must not be copied from the earlier notes.

Live EOS rejected a multiline SSH shell command before shell quoting could
protect the embedded configuration. Snippet delivery now base64-encodes only
file content into a single-line remote command, retaining the atomic rename.
The regression test rejects SSH newlines and verifies exact decoded content;
all 19 tenant-flow tests pass. Forwarding and NFS remain unqualified at this point.

ToR1 applied the encoded snippet. All four DPU BGP sessions established and
accepted 11 EVPN routes each; the inter-ToR session also established. ToR1
Vrf_1 installed host 192.168.49.5/32 via DPU2 VTEP 10.120.0.245, VNI 61325,
and service 192.168.51.201/32 via 10.125.0.2 on Ethernet6. Both hosts and DPUs
reached core Ready. REST still reported Initializing while site-agent inventory
publication timed out and workers skipped stale updates.

The REST PostgreSQL pod (`postgres/postgres-0`) had CPU limit 500m and showed
6,347 throttled periods out of 11,375, with 3,724,883,416 throttled microseconds.
The NICo guest had about 23 GiB available. Runtime mitigation changed its
StatefulSet CPU limit to 2 and request to 500m, preserving memory limit 512Mi
and request 256Mi. This restarts that pod; rollback CPU limit/request are
500m/250m. Inventory recovery still needs observation. All 150 demo unit tests
passed after the installer and snippet-transfer fixes.

REST inventory caught up after the PostgreSQL CPU adjustment; both machines
became Ready. Empty Server Cluster creation is now live-tested on 4.18:
`spark4-nfs-tenant-1` created cluster 1, VPC 2, VNI 3, VNet 1, VLAN 2 and
198.18.250.0/24 IPAM resources without any server attachment. Both list and
detail responses omit `servers` for this empty membership. The helper now
normalizes an absent field to an empty list; explicit null/malformed membership
remains invalid and absence cannot confirm a requested nonempty attachment.
Two regression tests cover empty readback and missing nonempty readback.

The initial remote snapshot also retained an older helper rejecting empty
membership; it failed before mutations and was replaced by the current local
helper. Following the successful API creation/readback mismatch, the runtime
resume explicitly verifies cluster 1's owner tag, site/admin/template IDs,
VPC 2 and empty membership before adoption. No cluster was deleted or recreated.

Both empty clusters subsequently passed membership readback: cluster 1/VPC 2
uses VNI 3, and cluster 2/VPC 3 uses VNI 8. NICo's explicit VNI pool was grown
through the admin API only after checking the matching Netris VPC readback;
the added values are not auto-assigned. The first NICo VPC is
436dfb74-918d-4298-8f53-1a7f69538770 (VNI 3), with compute prefix
c1687558-14af-4283-bd7e-d26c9f4a11b7, 10.123.0.8/29. The second remains in
progress. The local runtime ledger records created IDs for safe inspection and
resumption, instead of blindly rerunning a fresh-allocation workflow.

Both NICo tenant networks are Ready. The second VPC is
bca56527-5eba-434d-a72e-4a13741b976b (VNI 8); prefix
3c07beeb-385e-489e-9168-bbaf90e5cf92 is 10.123.0.16/29. NFS was configured
on the existing persistent ext4 volume at 198.18.250.10, allowing only
10.123.0.8/29. `/srv/nfs/vpc/qualification` is UID/GID 1000 and mode 0770.
This configures the export but does not yet prove tenant access or isolation.

ToR2 applied both tenant route-target snippets. Instances were created:
- Host1: 1e11a45a-279d-4224-8dbc-db0975c8c8a2, 10.123.0.9/31 via 10.123.0.8.
- Host2: c659834d-0a43-4eeb-8cae-4af6bbb930ca, 10.123.0.17/31 via 10.123.0.16.
Both fetched the 2,829,189,120-byte OS image through the temporary admin NIC.
The installer override caused another installer entry after reboot; it was
replaced with an exit override and Redfish Once/Hdd was armed without resetting
an active installer. Both subsequently booted the installed OS.

Explicit metadata/NFS routes through ens19np0 returned metadata HTTP200 on both
hosts. Normal NICo instance reboot requests were accepted using PATCH with
triggerReboot=true and rebootWithCustomIpxe=false. After that reboot, the route
drop-ins existed but had length zero; the underlying durability cause is not
established. Rewrote, fsynced and read back 170/174 bytes, then checked that
cloud-init clean preserved the files. Graceful guest reboot qualification is
in progress. The original tenant flow also encountered a transient Keycloak
acquisition failure during read-only polling; the runtime continuation resumes
existing instances and retries that read-only failure, without reallocating them.

Graceful reboot passed: both saved /32 routes survived, and cloud-init completed
in about 18 seconds using DataSourceEc2 with `errors: []`. Recoverable warnings
remain for absent metadata network information and phone-home tries type. NFS
route readback uses 10.123.0.9 via 10.123.0.8 on Host1 and 10.123.0.17 via
10.123.0.16 on Host2, both on ens19np0. Live metadata returned HTTP200 through
the same DPU paths. Intermittent lab token acquisition failed during polling;
an independent acquisition succeeded without exposing the token.


### Spark4 final two-VPC NFS result: PASSED

At approximately 02:08 UTC on 2026-10-16, storage server 3 was attached only to
cluster 1/VPC 2/VNI 3; cluster 2/VPC 3/VNI 8 remained empty. Both NICo instances
reported Ready and BootCompleted. After switch convergence, the ordered test
passed:

1. Host1, 10.123.0.9: NFSv4.2 mount, UID1000 write, fsync and exact readback of
   118,784 bytes succeeded.
2. Host2, 10.123.0.17: its own DPU gateway remained reachable, but storage TCP
   2049 was blocked and the NFS mount failed.
3. Host1 repeated the successful mount/write/fsync/readback, ruling out a
   storage outage as the reason for the negative test.

Each probe disabled enp0s3 and restored it in a finally block. Both admin links
were explicitly verified UP afterward. Evidence on Spark4:
`/home/dt-admin/.local/state/codex-tmux/netris4-qualify-nfs.log` (exit 0), and
`/home/dt-admin/nico-netris-spark4-47a04171/logs/nfs-qualified.complete`.
Resource IDs and matching VNIs are in `logs/tenant-networks.json` under that base.
The storage path uses NICo-owned DPUs and both Netris-managed ToRs. Spark5 was
not modified. No VM images were rebuilt during this rollout continuation.

The successful run still uses the runtime admin attachment, local DPF chart and
image caches, explicit DPU peer/service route-target snippets, persistent tenant
metadata/NFS routes, and one-time disk boot recovery. The temporary exit PXE
overrides remain; normal NICo instance reboot requests have cleared the installer
selection. These runtime changes must be folded into reproducible configuration
before claiming a clean unattended deployment. The remote snapshot initially
lacked the current empty-cluster helper and isolation test; both were explicitly
copied before qualification. The example sources and regression tests capture
the empty-membership readback, enrollment address normalization, and single-line
EOS snippet delivery fixes.

### Spark5 clean ARM rebuild in progress (2026-10-16 UTC)

The old deployment, ARM probe stacks and owned NFS test volume were removed.
The MR #260 snapshot at `43da2490af5a41f8a32fd43edd5800f6ae3c5b04`
was rebuilt with native ARM ToRs. The clean switch image is
`sha256:ae48ce88389e517009e7f75523be592cd6323bbeca0f67b09b2c2374b021c8ca`;
forwarding, VLAN withdrawal/restoration, reboot and native health passed before
root-stack deployment. Standalone NFSv4, root squash, persistent data and
mount dependency tests also passed. These are separate from tenant acceptance.

No license is embedded in source or images. The previous running controller
had a multiline license, preserved privately for replacement. Runtime VM env
rejects newlines, so the license helper now accepts a strict `base64:` envelope
and verifies the decoded value against API readback. Activation on the new
controller remains pending at this checkpoint.

All 13 fresh VMs are running. NICo's first-boot retry after DNS repair passed.
Its runtime egress link incorrectly used gateway `10.0.2.2` as DNS; direct
queries to the actual VM DNS proxy `10.0.2.3` succeeded. A networkd drop-in
persists that correction, and CoreDNS was restarted. Public Helm resolution
inside Kubernetes still failed, so this does not claim complete cluster DNS
recovery. Cached Kamaji/API images were temporarily used with IfNotPresent;
Kamaji reconciles the child API deployment, making DNS repair necessary too.

The fresh NICo image lacked the pinned HBN/DTS charts in its local registry.
The same verified chart archives recorded above were fetched and pushed to
that runtime cache; all four templates were pointed at the existing trusted
`oci://192.168.49.250:32443/nico` endpoint. This unblocked both DPUs into OS
Installing. These chart-cache repairs remain runtime steps.

Storage has persistent MTU 9000 and `198.18.250.10/24`. Its new, empty 32 GiB
volume was verified as `/dev/disk/by-id/virtio-1a97d47793ff438a9521` before
formatting; ext4 UUID is `5f134e68-f056-48c5-bbd8-ab819743b3d5`.
The NFS export remains disabled until the tenant prefix is allocated.
Full controller enrollment, tenant forwarding and NFS isolation are pending.

At the next checkpoint, Netris bootstrap and exact license readback passed.
Offline acceptance confirmed 34 cached application images, all 51 pods ready
or completed, authenticated API and all 17 SQL jobs successful. The first
runner stopped at OOB reachability: both ARM ToRs could communicate, but the
controller's initial TAP/network namespace had disappeared. `vm network
reconcile --machine nico-netris-demo-netris` diagnosed an absent TAP and unowned
namespace and required stop/start. The supported CLI stop/start repaired it;
reconciliation reports attached and controller-to-ToR1 ICMP now passes. The
controller is reloading its image cache after reboot; the continuation log is
`/home/dt-admin/.local/state/codex-tmux/netris-e2e-resume.log`.

Both DPU installations reached reboot but left their VMs stopped. Starting
those two VMs completed the power cycle, and both DPF Kubernetes nodes are
Ready. Their published DPU base image predates the MR's existing MST unit fix;
copying the current `library/dpu/vm-dpu-mst.service` into both guests made MST
active. Public runtime images were also absent from the new DPU OS, so their
actual scheduled references are being mirrored in NICo's local registry and
`/etc/containerd/certs.d` points at `192.168.50.250:32000`. The SR-IOV plugin's
pinned digest is preserved. These remain runtime repairs, not claims that the
published base-image dependency was rebuilt. Tenant NFS is still unqualified.

### Spark5 continuation: controller and physical qualification

The Netris network attachment was recovered by a supported stop/start. OOB
reachability then passed. Traefik's default probes repeatedly killed startup
under x86 emulation; the chart override now gives its existing `/ping` endpoint
a bounded startup probe and ten-second probe timeouts. The rendered live
Deployment was verified Ready. This override and the license helper repair
were applied after the cached controller image build; they are not baked into
that image digest. Intermittent API 502s occurred during site creation. Readback
confirmed exactly one `nico-netris-lab` site (ID 1), with hardware still empty.

Both DPUs now run all scheduled Kubernetes workloads. The stale cached DHCP
payload was repaired using the pinned upstream Dockerfile and existing ARM
binary; local image digest is
`sha256:d747362d957f27b617d17ac9e570f800b3a6921f3452210ec35514a895d8a6a4`.
These registry and guest repairs remain reproducibility gaps for a fully
unattended fresh deployment.

All four disposable BMCs passed DHCP, Redfish reachability, and isolated
ForceOff/On tests, then were removed. The fabric fixture exposed an overlong
Linux bridge name, now shortened to `br-qualify`. Its temporary server also
shared the live storage MAC; smoke fixtures now use distinct `6e:fa` addresses.
Both regressions are covered; the demo suite passes 173 tests. The corrected
physical NFS run is in progress. Agent enrollment and tenant NFS isolation are
not yet qualified on this fresh deployment.

The first corrected fabric run failed ARP. Inspection found ToR1's DPU-facing
NICs referenced dead network namespace owners. NICo's admin and fabric NICs had
the same stale-attachment condition. Supported `vm stop` / `vm start` rebuilt
ToR1 attachments; NICo is undergoing the same recovery. No daemon replacement
or direct hypervisor manipulation was used.

After ToR1 restart, the two-ToR VLAN 4090 NFS test passed: 1500-byte IP packet
reachability, NFSv4 read/write, root squash, idempotent configuration, persistent
data after storage restart, and mount dependency. Disposable VMs and volume
were removed and temporary bridges restored. This is physical forwarding
acceptance, not yet a managed VPC or jumbo-MTU/throughput qualification.

NICo recovered after its supported stop/start; authenticated REST and all core
NICo workloads are healthy again. Enrollment exposed two further integration
bugs: Netris rejects preliminary inventory port counts 6/2 (the supported
example value is 16), and starting the configuration agent synchronously before
its monitor creates an inventory dependency cycle. The installer now enables
monitoring and the retry timer first, then requests asynchronous reconciliation.
Live metadata and controller-driven FRR changes remain required by the verifier.
Regression coverage passes in the 174-test demo suite. Both switches are
registered; live control verification is running. Default VPC ID 1 / VNI 4 was
read back from this fresh controller.

Both ARM agents passed live metadata and controller-driven ASN changes:
ToR1 4200000111, ToR2 4200000112. OOB passed after enrollment, and Netris
registered inter-switch link 270. The filtered service peer is ID 1. NICo's
persistent transit drop-in is under `05-vm-nico-fabric.network.d`.

Using the fresh DPU ASNs 4268060453 / 4268060439 and default VPC 1 / VNI 4,
the boot-route snippet brought up all four DPU BGP sessions and the inter-ToR
session. EVPN routes are exchanged. Service transit ping and bidirectional BGP
traffic also passed. NICo advanced to host initialization. Both blank compute
VMs had exhausted their earlier firmware boot attempts; they are being restarted
to retry native mlx5 boot through the now-configured DPU fabric. No temporary
admin NICs have been added to these hosts.

2026-10-16 Spark5 fresh-build continuation, approximately 18:55 UTC:
The native-only host boot path did not complete. A runtime-only
`vm.spark5-admin.yaml` adds temporary administrative NICs to host1/host2,
with identity-preserving Scout PXE overrides. Both hosts registered their
native mlx5 interfaces and reached core and REST Ready with no health alerts.
Applying that overlay through `vm stack up --force` unexpectedly also restarted
Netris, NICo, ToR1 and both DPUs; all recovered, including controller readiness.
This remains a reconciliation issue to investigate, not a clean unattended
rollout result. The base manifest still has no temporary host admin NICs.

Fresh owned tenant clusters 1/2 map to Netris VPCs 2/3 and VNIs 3/8. NICo
prefixes are 10.123.0.8/29 and 10.123.0.16/29. Storage exports only the first
prefix. Before storage membership exists, Netris generates no tenant VRFs on
ToR2. The tenant NVUE snippet previously supplied only route-target policy,
causing native apply to fail with missing `evpn`. It now includes the verified
VPC VNI; regression coverage and all 175 demo tests pass. Both policies applied
through the actual Netris agent, with exact FRR route-target readback.

Instances 1c691ae6-6dc1-4e50-80c1-d9a60d24ad6f and
bcce7f90-c160-44cd-b55c-0acdf9c488bd were created and recorded immediately in
the runtime ledger. Installer overrides preserve NICo's selected image URL,
SHA256 and interface identities while using the temporary administrative NICs.
Installation, managed tenant NFS isolation and new throughput remain pending
at this checkpoint. Physical two-ToR NFS qualification passed earlier; it
must not be mistaken for managed tenant isolation or jumbo-MTU performance.

19:01 UTC: both host images installed and booted successfully. At the user's
request, removed both temporary host admin NICs by applying the base manifest.
A noninteractive reconciliation preview listed only the two hosts; the actual
apply restarted only those hosts (19:00:27 UTC). Both now expose only loopback
and native ens19np0, with 10.123.0.9/31 and 10.123.0.17/31, MTU 9000.
Cloud-init completed using DataSourceEc2, and both phone-home POSTs returned
HTTP 200 through their DPU gateways. Both host BGP peers are Established.
NICo core reports both instances Ready/Synced. REST inventory was still
Provisioning at this checkpoint. Native installed-disk boot now works without
admin NICs; this does not resolve the earlier native PXE installation failure.
Temporary per-host /32 route additions disappeared on this restart; ordinary
native DHCP defaults now carry metadata and storage traffic correctly.

19:08 UTC final tenant qualification: PASSED with temporary host admin NICs
physically removed. Netris attached storage only to tenant 1; tenant 2 remained
empty. The compatibility attachment was derived from live cluster/VNet/port
inventory. Tenant 1 mounted NFSv4.2, wrote/fsynced/read 118784 bytes as UID1000;
tenant 2 reached its own DPU gateway but could not connect to storage TCP2049
or mount the export; tenant 1 passed again. Repeated that complete sequence
after both installed hosts and ToR2 rebooted, with new boot IDs verified.
ToR2 restored the persisted configuration and forwarding automatically.

End-to-end 9000-byte IP packets passed from host1 to storage without fragmentation.
Three single-reader 1 GiB NFSv4.2 O_DIRECT reads measured 140.07, 123.01 and
123.80 MiB/s (1.175, 1.032 and 1.039 Gbps). Median: 123.80 MiB/s / 1.039 Gbps.
Client cache was bypassed; server cache was uncontrolled. Negotiated rsize/wsize
were 262144. This is not an iperf result or a cold-storage benchmark. An initial
root-run read was denied by root squashing; the successful reads used UID1000.

Normal NICo instance reboot cleared the custom install flag, but selected the
native PXE path, which failed and fell through to IPv6 firmware boot. BMC
Once/Hdd/UEFI + ForceRestart restored both installed hosts without admin NICs.
Thus native disk boot and post-reboot forwarding pass; native PXE installation
and unattended normal NICo reboot remain unresolved. Temporary boot overrides
were cleared. Original controller PXE network attachment, DHCP lease mapping
and service-return routes were restored from their runtime backups.

The rebuilt example images reused published parent images and required the
runtime repairs documented above. Several source fixes postdate their image
builds; this is successful runtime qualification with known boot/automation
limitations, not proof of a fresh unattended deployment from those image pins.
No external OCI publication, Git commit or push was performed.

## Spark4 retained-lab tenancy acceptance — 2026-10-20

The ordered tenant flow completed with exit 0 in the retained
`nico-netris-c8859130` lab. Both discovered machines reached Ready before fresh
allocation. Netris allocated VNI 3 (VPC 2, cluster 1) and VNI 8 (VPC 3, cluster 2).
NICo allocated `10.123.0.8/29` and `10.123.0.16/29`; both Ubuntu instances booted,
completed cloud-init, phoned home and reached Ready. Storage joined only VPC 1.

The positive/negative/positive qualification passed: VPC 1 mounted, wrote,
fsynced and read 118784 bytes; VPC 2 reached its tenant gateway but could not
connect to storage TCP or mount NFS; VPC 1 passed again immediately afterward.
One Netris authentication HTTP 502 recovered through the existing retry helper.
No failed tenant step was resumed or partially adopted.

This was retained-lab acceptance, not a fresh image build/deployment. The EVPN
reconciler had been installed live on the ARM ToRs. During provisioning, the
missing controller route for the tenant provider block was found and installed
using `scripts/02_tenant_routes.py`. The allocation wrapper now invokes that
helper before mutations; a new untouched deployment still needs qualification.
`scripts/02_tenant_plan.py` generated the plan from current Ready inventory.

Durable Spark4 logs: `/home/dt-admin/.local/state/codex-tmux/vm-tenant-plan.log`
and `/home/dt-admin/.local/state/codex-tmux/vm-tenant-e2e.log`. All lab VMs were
left running. Finished tmux sessions were removed; logs were retained.
