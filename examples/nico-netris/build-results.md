<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Spark2 image build results

The October 13, 2026 build ran on `spark2` (`spark-devtech2`), native ARM64/KVM,
using `/usr/local/bin/vm`. Client and running daemon executable hashes matched.
Artifacts are in that user's default local `vm` image store, not an OCI registry.

## Local artifacts

| Local image | Image hash prefix | Result |
| --- | --- | --- |
| `nico-netris/compute-target` | `23040565ff75` | Built from the existing blank host recipe; content matches the cached target |
| `nico-netris/dpu-target` | `e53a2295da1a` | Built from the existing blank DPU recipe; content matches the cached target |
| `nico-netris/nfs-storage` | `99e8f457dbcd` | New ARM64 image with NFSv4 packages and explicit runtime configuration |
| `nico-netris/compute-os` | `53f3f9c8d6fa` | New ARM64 tenant OS with NFS client packages and existing FMDS/BGP integration |
| `nico-netris/bmc` | `082719e5ce05` | Built from the existing ARM64 BMC recipe |
| `nico-netris/dpu-os` | `4cec308e0934` | Reused existing `nico-local-dpf/dpu-os` bytes by local tag |
| `nico-netris/netris-controller-cached` | `6fb8d5feed5be` | Build-time software cache; disconnected initialization, all 20 application images, all 26 pods, and authenticated API passed with TCG health-check adjustments |
| `nico-netris/netris-controller-bootstrap` | `9f5202ca7d45` | Built Ubuntu 22.04 amd64 bootstrap image under TCG; runtime readiness passed with fixes and emulation probe adjustments |
| `nico-netris/nico-controller` | `4cc7884690a4` | Built native ARM64 two-system NICo/DPF lab child; integrated service routes remain unqualified |
| `nico-netris/nico-controller-base` | `babdb1c3c65f` | Reused existing `library/nico-dpf-arm64:latest` bytes by local tag; not the final lab controller |

NFS, compute OS, and BMC use Ubuntu parent
`sha256:1cc56e7c7de956d4318739608b7fff3fbb814d56ffb7b2afa85280515f8055d8`.
The BMC intermediate parent is
`sha256:f899da77cbee2c298c6d907251d5251c92bfb62f27e59166a88d3cdef4ca684d`.
The ARM64 tenant BGP helper was cross-compiled from this checkout using Go
1.26.7; its SHA-256 is
`e8fb27f7b5eb2750881cf9e29c67b09094d2070bf125d0410cf072f5abddc8e6`.
The reused DPU and controller retain their existing parent chains and source
versions; they were not rebuilt against the current source pin. Requalification
against the final integrated topology remains required.

## Build workspace and logs

Remote workspace: `/home/devtech2/nico-netris-build-20261013`.
The build used the copied `source/` snapshot with `examples/nico-local-dpf`.
During this work the local checkout moved that example to `examples/nico-local`;
the Netris example's current source paths now follow that layout, and a two-host
input-rendering regression passes. The completed image builds were not rerun
against those later source changes. The original remote snapshot is retained;
this report is also copied to the remote workspace root.
The successful build log is
`/home/devtech2/.local/state/codex-tmux/vm-nico-netris-images-20261013-r3.log`.
Earlier logs record a corrected duplicate-parent invocation and a canceled
attempt to derive from an FMDS-only tenant image. The successful compute build
starts from Ubuntu and installs the FMDS configuration during provisioning.

## Validation

The storage smoke test passed on spark2 with exit status 0. It verified real
NFSv4 mount/write/read traffic, root squashing, rejection of unrestricted client
CIDRs, repeated configuration, data persistence across VM stop/start, and server
shutdown when the data mount stops. Both disposable VMs and their data volume
were removed. The successful test log is
`/home/devtech2/.local/state/codex-tmux/vm-nico-netris-smoke-20261013-r2.log`.

The initial test reached successful file transfer but attempted SSH before
restart readiness. The corrected test uses stack readiness after restart.
Shell syntax, local documentation links, and stack validation also passed.
Compute provisioning, BMC lifecycle, DPU forwarding, controller reconciliation,
management-path isolation, and cross-VPC denial were not qualified by this
storage-only test.

## SONiC and controller follow-up

The official upstream SONiC x86 virtual disk was downloaded and packaged through
`vm image build` as `nico-netris/sonic-upstream-probe`, image hash
`3ac99844ba174b7d461ccc3a94da97360086d6cb7072391cb49f6f076ef79041`.
This is community SONiC, not Dell Enterprise SONiC. The compressed input SHA-256 is
`3960660b9e911af515cb89fcfcca58aaf0b333762007adf6b2ebdd8966d50000`;
the decompressed qcow2 SHA-256 is
`69198abb46695a3504a0dbf2229e55bba85d150eb3496322112a7a4b351b8fac`.
The source is the mutable official
[virtual-switch artifact endpoint](https://sonic-build.azurewebsites.net/api/sonic/artifacts?branchName=master&platform=vs&target=target/sonic-vs.img.gz);
the hashes identify the downloaded bytes.

`sonic-disk/` validates the checksum, qcow2 header, and absence of a backing disk
before packaging. Its three packaging tests passed.
`tests/sonic-emulation/vm.yaml` prepares a 4 GiB x86 guest using TCG on ARM64.
After authorization to stop the legacy NICo lab, the guest booted under TCG
and accepted console login. `show version` identifies master.1245866-89144c526
on the x86_64 virtual platform. Data MACs `52:54:00:6e:02:01` and
`52:54:00:6e:02:02` appear as eth1 and eth2; the egress NIC is eth0.
The initial swss startup exceeded 90 seconds. Temporary guest-only systemd
overrides increased startup timeouts to 600 seconds for swss, syncd, bgp,
teamd, and lldp. The swss, syncd, and bgp services subsequently became active. The final
interface table populated with Ethernet0 through Ethernet124, all operationally
down with no endpoint peers attached. eventd remained failed. Forwarding and
Dell qualification remain pending. The probe VM and its two networks were
removed; its local image was retained. The complete serial diagnostic log is
`/home/devtech2/.local/state/codex-tmux/vm-netris-sonic-emulation-console.log`.

[Dell's public download page](https://www.dell.com/en-ca/shop/software/lp/software-downloads)
listed Enterprise SONiC 4.6.0 GNS3 media, but the download returned HTTP 403.
No ready-to-use Dell ARM virtual image was found. Upstream non-amd64 build support
is being discussed in [PR 25591](https://github.com/sonic-net/sonic-buildimage/pull/25591);
that is not evidence of an available Dell ARM virtual image.

The pinned public [Netris installer](https://get.netris.ai/) accepts x86_64;
its ARM architecture cases are disabled. `netris-controller/` prepares an Ubuntu
22.04 amd64 bootstrap image for TCG, assuming installation requires no license.
The installer SHA-256 is
`41f81254355c1542fb2f89f5e9198514a17bbe2b509c5b7187e4527fbf7d633a`.
The recipe selects installer release 4.6.0 (single-node chart 2.8.1). This is an
installation experiment, not a qualified pairing with Dell SONiC 4.6.0.
The bootstrap image built successfully under TCG on spark2 in 9 minutes 40
seconds. Its full hash is
`f9bf151cd56cfb18554eef4e135c2f4263554827cb22ce1df5aed91926f62740`.
The Ubuntu base checksum resolved to
`012d81fade7e8ff4428fc35dfeee711d66d1f47d5ea9c5c8ced96a85b959835c`.
The build log is
`/home/devtech2/.local/state/codex-tmux/vm-netris-bootstrap-build.log`.
First-boot testing found an ordering cycle between multi-user.target and
cloud-final.service. The recipe now enables the installer from cloud-init.target.
A systemd regression check reproduces the old cycle and passes the corrected
unit. The corrected rebuild completed in 8 minutes 44 seconds as
`4111db07791b4b9ea0259e2b5a4da6ba4e16912911706e4a7a315c0e75de9654`.
Its build log is `vm-netris-bootstrap-build-r2.log` in the same directory.
The first image hash above has the original ordering defect. Installation
qualification ran in a disposable guest with the corrected unit;
K3s, DNS, metrics, cert-manager, and the database services became available.
The four-vCPU TCG guest experienced slow image unpacking, API timeouts, and
readiness failures. It was restarted with eight vCPUs through the supported
stack resource update, retaining its disk. The corrected bootstrap service
automatically resumed after cloud-init on that reboot. Graphite and the web
backend repeatedly failed the vendor chart's liveness
checks before their HTTP listeners became available. A test-only adjustment
adds ten-minute HTTP startup probes and ten-second probe timeouts, preserving
the vendor HTTP paths and readiness/liveness checks. Graphite's unhealthy old
pod was replaced to apply the new StatefulSet revision. Reproduction is in
`tests/netris-bootstrap/emulation-probes.py`; these changes are not baked into
the bootstrap image. With these adjustments, all application pods became Ready
and the loopback-published HTTPS endpoint returned HTTP 200.

The final wrapper check then exposed another compatibility issue: the vendor's
kubectl rejects `rollout status --all`. The wrapper now uses
`wait --for=condition=Available deployment --all`. The completion regression
`tests/netris-bootstrap/test-readiness.sh` failed against the old wrapper (no
completion marker), then passed after the in-guest script was corrected and
bootstrap rerun. It checks the completion marker, active bootstrap service,
deployment availability, and HTTPS. The final reusable image rebuilt in
7 minutes 10 seconds as
`9f5202ca7d45f602f38ea535e2d39225c0dd125415911bef9faa6d8d9de5ec87`,
with log `vm-netris-bootstrap-build-r3.log`. It supersedes both earlier
bootstrap hashes. This run used the original image with both wrapper fixes
applied in place; it is not a separate clean install from the final rebuild.
No license input was supplied. Authentication, switch enrollment, and VPC
forwarding were not tested. The disposable Netris VM was removed after the
successful regression; host loopback port 18444 is no longer listening.
Runtime installation creates a fresh administrator password and keeps installer output root-only.

The NICo controller helper binaries and two-host topology inputs are prepared.
`nico-controller/build.sh` builds the final child using existing lab recipes and
requires 36 GiB available RAM. The first build ran with 8 vCPUs and failed
because Kubernetes reported
insufficient CPU to schedule nico-api. The build script now requests 16 vCPUs;
a retry was held at the memory preflight while the Netris build was running.
The subsequent 16-vCPU build passed NICo API/REST scheduling and built the Scout,
iPXE, PXE registry, CNI, and DPF hardware chart artifacts. The build completed
in 51 minutes 39 seconds plus artifact packaging, producing
`4cc7884690a4258897d766232766e6810849b4c51b23809cbf42864d84577c8a`
(39.4 GiB compressed child). The final API rollout, selected DPU BFB readiness,
and static host OS configuration passed during construction. Applications were
stopped for capture; first-boot integrated topology qualification remains open.
The successful log is `vm-netris-nico-controller-build-r3.log` in the log
directory above; its job exited 0. Netris service-route
integration, vendor compatibility, and integrated VPC acceptance remain open.

## Host resource changes

With explicit user authorization, all 13 previously running `nico-local-dpf-*`
lab VMs were stopped and their disks retained. The already-stopped controller
was left stopped. Two compute guests required forced stops after the graceful
shutdown timeout. No `dpf-test-*` VM was stopped or modified.

## Netris support boundary for community SONiC

Follow-up inspection found no documented Netris support for the upstream
`master.1245866-89144c526` virtual-switch image used by this experiment.
The [current compatibility matrix](https://docs.netris.io/en/latest/supported-platform-matrix.html)
lists Dell/BCM SONiC 4.5, not upstream community SONiC. The
[archived 4.7 matrix](https://www.netris.ai/docs/en/4.7/supported-platform-matrix.html)
also listed EdgeCore SONiC 202211-331; that named distribution/version does not
qualify arbitrary upstream virtual-switch builds.

Inspection of the pinned installer identifies a concrete enrollment gap for
our controller 4.6.0: its Dell path selects agent 4.6.0.004, but its EdgeCore
version matrix contains no 4.6.0 entry. A non-Dell node passed as `switch`
selects that EdgeCore path and exits unsupported without an explicit custom
agent override. The alternate legacy path selects agent 3.3.0.002; it is not
evidence of compatibility with controller 4.6.0. The EdgeCore installation
also applies distribution-specific Python 3.9 CLI patches. No override,
vendor impersonation, agent installation, or enrollment was performed.

The next supported target is Dell SONiC 4.5 media with the matching Netris
agent. Community SONiC enrollment would be a separate compatibility experiment,
requiring an appropriate agent and proof of configuration and forwarding;
boot success alone does not resolve this gap.

## Arista vEOS follow-up

The user-supplied `vEOS-lab-4.34.7M.qcow2` was copied from local Downloads to
`source/examples/nico-netris/veos-disk/inputs/` on spark2. Vendor media remains
in the ignored input directory. Its SHA256 is
`77d286b35804485ab489952165b8ba28d4a90412c4fb36e26fe5c7fc3c9b7ba8`.
The packaging build completed successfully and created `nico-netris/veos-lab`:
`5bc26cea5ee4f395d84d45395768806e76be8e6b1c6e4fdccc9ab6ae93f87388`.
The local transfer/build log is
`/home/awrenn/.local/state/codex-tmux/vm-netris-veos-transfer-build.log`.

The disk-only probe started its included Aboot 8.0.2-32351763 and then EOS
4.34.7M under TCG on spark2; no separate Aboot ISO was required. This corrects
the earlier assumption that this input would need a separately downloaded ISO.
EOS reports `Architecture: i386` in its boot banner. The controller-matched
Netris RPM at `https://minio-api.netris.dev/arista/vxpd-arista-4.6.0.020.rpm`
returned HTTP 200; its RPM header identifies `netris-arista-sw`, version
4.6.0.020, architecture `x86_64`. Guest architecture verification and enrollment
are pending; no agent has been installed.


### 64-bit variant

The user subsequently supplied `vEOS64-lab-4.34.7M.qcow2`. Its source SHA256 is
`4d65f1567e4c4d62872cd67626c5e5965d83fb4fe441c079fe722c79e03d749a`.
The unchanged-disk packaging build on spark2 produced `nico-netris/veos64-lab`:
`010d406ee80baead02a2e9b394bdd9ccc98e2a436330f3e9ff53a0c539d15204`.
The transfer/build log is
`/home/awrenn/.local/state/codex-tmux/vm-netris-veos64-build.log`.
The recipe default and disposable probe now select this 64-bit variant.
The earlier probe was removed; its initialization wait was manually skipped
for console diagnostics, so that run did not establish full EOS readiness.

The 64-bit disk booted its included Aboot and EOS 4.34.7M. The initial
2-vCPU/4-GiB run remained in EOS initialization until its wait was manually
skipped; admin login then could not contact AAA. A retry with 4 vCPUs and
8 GiB accepted admin login approximately eight minutes after startup. Its
initialization wait was also manually skipped at seven minutes, so this is
not an uninterrupted-boot readiness pass or proof that 4 GiB is insufficient.
`show version` identified Arista vEOS-lab 4.34.7M; `uname -m` and
`rpm --eval '%{_arch}'` both returned `x86_64`.

Management1, Ethernet1, and Ethernet2 reported connected. Linux interface MACs
mapped the first declared NIC to Management1, the second to Ethernet1, and
vm's automatic egress NIC to Ethernet2. The probe network names now reflect
that observed mapping. ZTP obtained 10.0.2.15/24 on Ethernet2 and attempted
CloudVision enrollment, which failed. No Netris agent was installed, controller
connected, or tenant forwarding tested. Persistent deployment must configure
management and disable vendor ZTP explicitly.

Console evidence is retained in ignored `output/veos64-emulation-4g-console.log`
and `output/veos64-emulation-8g-console.log`. Both disposable switch runs and
their networks were removed; the original and 64-bit packaged images remain
in spark2's image store. Next qualification is uninterrupted startup, followed
by Netris enrollment on a dedicated management network and actual forwarding.

## Arista enrollment qualification (2026-10-13)

A fresh `tests/arista-enrollment/vm.yaml` stack on spark2 booted the x86_64
Netris controller and vEOS64 4.34.7M with TCG. Both initial EOS boot and its
ZTP-disable reboot completed without interrupting Aboot. Controller readiness
and authenticated API access passed. Management communication between
10.77.0.10 and 10.77.0.11 passed.

Created the disposable site, IPAM allocation/subnets, and Arista inventory
record through the API. The agent RPM 4.6.0.020 was downloaded on the controller
and transferred over management SSH because the switch's direct download reset.
EOS reported the extension installed and enabled at boot; `netris-sw.service`
was running and collectd connected to controller TCP 2003.

**Enrollment did not pass.** The live inventory's `platform` and
`conductorVersion` remained null. The switch agent repeatedly reported
`db.New unexpected end of JSON input`; controller gRPC logs repeatedly reported
`[ERROR] license key not found`. TCP 50051 was reachable and controller hostname
resolution worked. No controller-driven EOS change or VPC forwarding was
verified. The inventory's `status: ok` alone is not a live connection test.
Installation without a license is therefore demonstrated, but operational
switch control without a license is not. A valid evaluation license may be
needed to continue this qualification.

The controller image now caches software at build time and passed disconnected
first-boot qualification below. This does not resolve the enrollment/license
limitation.

The first full software-cache build failed while converting the vendor gRPC
image to a Docker archive. Ubuntu 22.04's Skopeo rejected a Docker layer media
type within that image's OCI manifest. The cache now writes OCI archives with
fully qualified runtime-name annotations instead. A regression test downloaded
the exact failing digest and verified that both its manifest digest and runtime
name survived; all four cache tests passed on Ubuntu 22.04. The full image was
rebuilt successfully with this change.

The corrected build completed successfully on spark2 in 15m11s, producing
`nico-netris/netris-controller-cached`:
`6fb8d5feed5be4bae50d5bf14ac2d977738901e8b91e48ca66394fd989c15266`.
All software-cache steps completed before shutdown, without initializing K3s
or creating controller credentials. Disconnected first-boot qualification passed with
`tests/netris-offline/vm.yaml` (`allow_egress: false`).


### Disconnected initialization acceptance

The cached controller booted on one isolated L2 network with no Internet egress.
Static management configuration supplied a default route and DNS forwarder
address on that network; neither router nor upstream DNS server exists there.
This satisfies K3s/CoreDNS configuration requirements while retaining isolation.
The network override must use the same `enp1s0` Netplan key as cloud-init and
disable both DHCP versions. CoreDNS needs a nonempty forwarder setting even
though cluster-local DNS can operate without reaching that forwarder.

K3s imported its airgap bundle and all 20 cached application images. Both Helm
charts installed from embedded chart content. Bootstrap and readiness passed,
all 26 pods were ready or completed, and `/api/v2/sites` returned HTTP 200 with
`isSuccess: true` after authentication using the runtime-generated password.
Credential-file permissions passed the acceptance check.

The TCG qualification used 8 vCPUs and 12 GiB, the existing health-check timing
adjustments, and replacement of the initial Graphite pod to apply its startup
probe. These are explicit runtime test settings, not baked controller state.
No switch was required for the image build or disconnected controller test.
The Arista enrollment stack now selects this cached image for future runs;
its previous enrollment result remains unqualified because of the license issue.

Retained spark2 logs under `/home/devtech2/.local/state/codex-tmux/`:
`vm-netris-offline-build-v4.log`, `vm-netris-offline-ready.log`, and
`vm-netris-offline-acceptance.log`. The first archive-format failure remains in
`vm-netris-offline-build-v3.log`.

The disposable enrollment and disconnected-test VMs and networks were removed
through `vm stack down --force`; both cleanup jobs exited successfully. The
cached image and retained logs remain on spark2.

## Scripted controller and VPC qualification (2026-10-13)

`run-demo.py` now owns a dedicated two-controller stack, bounded startup waits,
API calls, and cleanup. The native NICo VM needs the explicit ARM firmware used
by the existing lab; omitting it produced no serial boot output. Netris remains
x86 under TCG and initializes from the cached image on an isolated network.

The first integrated boot exposed inherited DNS search domains in NICo pods.
Fully qualified internal names fell through to host-domain searches that timed
out, leaving the NICo API unready and REST workers crash-looping. The example's
`configure-nico-dns.py` supplies cluster-only searches and the cluster DNS service
to NICo and Temporal workloads. It replaces site-agent pods that retain old DNS
settings and can resume a failed first boot once after the repair. No library or
stack schema changes are needed.

Run `vm-netris-demo-run2` passed authenticated access to both controllers, created
a NICo FNN VPC and observed `Ready`, and created/read back a Netris site and VNet.
NICo first-boot recovery passed. Both VMs and all four networks were removed.
The fixes were applied through the maintained helpers during that investigation.
The subsequent `vm-netris-demo-clean` run repeated startup and both object
creations from fresh VMs using only `run-demo.py`, with no separate recovery
commands. NICo first boot completed without a retry. Cleanup passed and stack
`ps` was empty. The run returned the documented exit 2 for the remaining fabric
integration boundary. All 17 focused regression tests passed. Logs remain under
`/home/devtech2/.local/state/codex-tmux/` on spark2.

This proves controller-level object creation without a license rejection at
those operations. It does not prove switch enrollment, a shared VNI/route-target
mapping, storage membership, or NFS traffic across the fabric.

## Automated two-ToR qualification (2026-10-13 Pacific)

The fresh `vm-netris-two-tors-v2` run on spark2 exercised the single
`run-demo.py` entrypoint with both controllers and two vEOS64 switches.
No manual recovery was needed during this run. It reused the existing images;
Netris and both switches had no automatic internet-egress interface.

Passed:

- NICo first boot and authenticated service-account API access.
- Netris initialization from its build-time cache and authenticated API access.
  All application pods were observed ready; Graphite had zero restarts.
- Creation of a NICo FNN VPC reaching `Ready`, and creation/readback of the
  Netris site and VNet.
- Concurrent, unattended EOS console bootstrap: normal boot, ZTP disable and
  reboot, management addresses `10.78.0.11`/`10.78.0.12`, and SSH authorization.
- Public SSH host-key collection using EOS's documented
  `show management ssh hostkey rsa public` command, followed by strict host-key
  verification for management SSH.
- Installation of the pinned cached Arista agent on both switches, with
  enrollment credentials retained inside the controller and sent over SSH stdin.

**Live switch enrollment failed.** Neither switch reported `platform` or
`conductorVersion` within the five-minute observation window. The controller's
current gRPC logs contained `license key not found`. The runner exited **1** and
removed all four VMs and all ten managed networks; subsequent stack `ps` was
empty. The completed tmux session was removed and its log retained at:

```text
spark2:~/.local/state/codex-tmux/vm-netris-two-tors-v2.log
```

The BGP ASN change test was correctly not attempted because live enrollment did
not pass. A Netris evaluation license or vendor-confirmed license-free operating
path is needed for the next qualification attempt. This result does not prove
that licensing is the only remaining compatibility issue with vEOS64 4.34.7M.
NICo/Netris tenant mapping, provisioning/service routes, compute/DPU deployment,
and NFS forwarding/isolation remain unfinished.

This work also corrected two automation issues: EOS does not expose its host
public keys at the assumed Linux `/etc/ssh` paths, and a replacement Graphite pod
can retain old health checks even when the StatefulSet template has been patched.
The waiter now reconciles templates and checks the actual replacement pod before
passing. Switch preparation overlaps controller initialization, and cleanup stops
its owned preparation process group before removing the stack.

All **36** focused regression tests passed locally and on spark2. Earlier
investigation logs are retained as `vm-netris-console.log`,
`vm-netris-two-tors.log`, `vm-netris-reconcile.log`, and
`vm-netris-reconcile-final.log`; their sessions and task VMs were cleaned up.

## Third-switch OOB forwarding (2026-10-13 Pacific)

The follow-up design replaces the shared controller/ToR management bridge with
separate cables into a third vEOS switch. The five-VM controller stack validates
on spark2. Netris, NICo OOB, and both ToR Management1 ports attach to Ethernet1–4;
Ethernet5–8 are reserved for the four BMCs. The BMCs and their power targets are
not yet launched. NICo retains its BMC gateway and provisioning services.

The OOB switch uses Vlan1 at `10.78.0.13/24` for management and leaves Management1
unused. `vm` correctly rejects attaching the same network twice to one VM, so
a Management1-to-own-data-port cable was not used. Nine NICs require the existing
`max_nic_slots: 9` setting. No runtime schema or base image changes were needed.
The enrollment runner now prepares three identities and includes the OOB switch
in cached agent installation and live qualification. Connectivity probes run
before and after enrollment. Three-switch controller enrollment has not been
run; the preceding two-ToR run's license blocker remains unresolved.

The independent `tests/oob-switch/run.py` test passed on spark2 in session
`vm-netris-oob-smoke-v3`, exit 0:

- Unattended EOS login, ZTP disable/reboot, eight access-port configuration,
  VLAN management address, and console-verified SSH host key succeeded.
- Two native Linux probes on separate switch ports reached one another in both
  directions, and both reached the VLAN management address. All four ICMP checks
  received three of three replies.
- Force-stopping the switch through `vm kill` broke probe-to-probe connectivity,
  demonstrating that the test path did not bypass the switch.
- All three VMs and nine managed networks were removed afterward.
- All 46 focused regression tests passed locally and on spark2.

The prior smoke run passed forwarding and management but timed out waiting for
EOS graceful shutdown. The negative test now uses explicit simulated power loss;
regressions also ensure that a guest-shell error cannot count as isolation.
The successful rerun log is retained on spark2 at
`~/.local/state/codex-tmux/vm-netris-oob-smoke-v3.log`.

This proves initial L2 forwarding and VLAN management, not Redfish, BMC DHCP/PXE,
NICo/Netris integration, or retention of the bootstrap VLAN after Netris pushes
configuration. Reserve Netris's static BMC-subnet address before BMC discovery.
The subsequent five-VM qualification is recorded below.


## Expanded checks without a license (2026-10-14 UTC)

The five-VM topology ran on spark2 using the installed client matching the
running daemon. NICo and the native probes used ARM64/KVM; Netris and all three
vEOS switches used x86 emulation. No license or hardware-backed secret was used.

The standalone NFS image acceptance passed again (`vm-netris-nfs-20261014`,
exit 0). A second acceptance run placed the native client behind ToR1 and the
NFS server behind ToR2, with a temporary VLAN 4090 trunk between them. This
passed 1500-byte IP packets without fragmentation, NFSv4 reads/writes, root
squash, rejection of unrestricted exports, idempotent configuration, persistence
across a storage VM restart, and the server's dependency on its data mount.
The fabric test exited 0, restored the data ports to VLAN 1 access mode, removed
VLAN 4090, and removed its two probe VMs and data volume. Its retained log is
`~/.local/state/codex-tmux/vm-netris-fabric-nfs-20261014.log` on spark2.

The controller run passed disconnected Netris initialization: all 20 cached
application images were present, all 26 pods were ready or completed, and the
API authenticated. Graphite initially hit container-creation timeouts under
TCG and subsequently recovered without a manual restart. Both controllers
reached one another through the OOB switch, and Netris reached all three switch
management addresses. NICo created an FNN VPC and observed `Ready`; Netris
created and read back a VNet. These separate API objects are not an integrated
or forwarding VPC.

The expanded checks are now available through
`python3 examples/nico-netris/run-demo.py --extended-checks`. The combined invocation in
`vm-netris-extended-20261014-v3` passed controller/cache readiness, both APIs,
OOB connectivity, separate VPC/VNet object creation, all four BMC power-control
checks, and the two-ToR NFS acceptance from a fresh five-VM stack. An advisory
lock prevents enrollment from changing switch configuration during child checks.


All four BMC ports passed DHCP and authenticated Redfish access from NICo.
The test host BMCs received `192.168.50.7` and `.8`; the DPU BMCs received `.5`
and `.6`, with no duplicate or controller-address conflict. Each BMC's
`ForceOff` request stopped only its declared blank target VM, Redfish reported
`Off`, and `On` returned that target to running while the other targets stayed
running. These are real VM power transitions, not just accepted HTTP requests.
The BMC test exited 0 and removed all eight VMs. The cached 79 MB BMC
container took about 18 minutes to transfer through the
emulated OOB switch; no external registry was needed.

Initial BMC test attempts exposed test defects: the registry uses HTTP,
`ip -j -4 address` omits the MAC field needed for interface selection, and the
host/DPU mock profiles use distinct factory credentials and Redfish system
paths. These were corrected with regressions before the successful checks.
No hardware-backed secret was accessed. Earlier attempts were terminated with
cleanup before restarting; the successful run is recorded in
`~/.local/state/codex-tmux/vm-netris-bmc-oob-20261014-v6.log`.

All 73 focused demo tests passed locally and on spark2, including ownership
refusal, target isolation, BMC profiles, fabric restoration, and combined-runner
failure handling. Twelve additional local packaging, input-rendering, cache,
and systemd tests passed; one optional external-registry download test was
skipped because Skopeo is absent on the test host. Shell syntax and stack
validation passed. No vmctl core/schema code or installed host binaries were
changed.


The first three-switch run was stopped cleanly after its pre-enrollment checks
passed, when bulk agent transfer exposed an automation defect. The SSH receiver
used `tee`, sending the entire RPM back over the same emulated OOB path even
though the controller discarded stdout. The receiver now writes a partial file
with `dd`, checks the switch-side SHA-256, and atomically renames it only after
verification. A transfer/checksum failure preserves any existing verified file
and removes the partial file. The transfer has a 30-minute bound and its caller
timeouts include copying and installation. Three regressions passed, and a
256 KiB live copy to ToR2 passed with checksum verification and cleanup.

The interrupted controller job exited 143; all five VMs and 17 managed networks
were removed before starting the corrected run. Unrelated `nico-local-dpf` and
`dpf-test` resources were left intact. The corrected controller/enrollment run
is logged in `~/.local/state/codex-tmux/vm-netris-three-switches-20261014-v2.log`.


The second controller run exposed a separate readiness defect: the image's
predicate checked Deployment availability and HTTPS, but omitted StatefulSet
pods. It declared readiness while Graphite was unready; the stricter offline
acceptance then correctly failed. Both APIs and OOB connectivity still passed,
and the runner exited 1 with its five VMs and networks removed before enrollment.
The readiness predicate now checks every pod, allowing completed jobs but
rejecting empty status, pending, terminating, or unready pods. The runtime helper
staging refreshes this predicate in existing cached images. Seven additional
regressions passed, including the observed available-Deployment/unready-Graphite
case. The complete combined rerun uses `run-demo.py --extended-checks` in session
`vm-netris-extended-20261014-v3`.


The combined v3 run passed every pre-enrollment stage listed above, then failed
while copying the 173,888,608-byte cached agent RPM to ToR1. Private diagnostics
confirmed `TimeoutExpired` for the silent `dd` transfer at 1800 seconds; no
credentials were included in the diagnostic output. TCP counters showed about
114 MB acknowledged after roughly 25 minutes, with 34 MB retransmitted. Small
OOB connectivity probes still passed after the enrollment failure. This run
therefore did not reach agent installation, three-switch live metadata, or the
license gate previously observed with two ToRs.

Temporary guest-side pacing trials did not improve throughput enough and were
reverted to the original `fq_codel` queue. Segmentation offloads were already
disabled. ToR1 management interface error counters were zero; these observations
do not establish the cause of TCP retransmissions. The remaining bulk-transfer
issue must be resolved or bounded differently before three-switch enrollment
can be qualified. No license, hardware-backed secret, or Git operation was used.

The combined runner exited 1 and removed its five controller/switch VMs and
17 managed networks. Final inventory showed no demo, BMC, or NFS test VMs,
networks, or volumes remaining; 28 unrelated DPF VMs were retained. The finished
tmux session was removed while preserving its log at
`~/.local/state/codex-tmux/vm-netris-extended-20261014-v3.log` on spark2.

## BMC application preload and OOB switch deferred (2026-10-14 UTC)

The default controller topology now uses two ToRs plus a shared `oob` bridge
connecting NICo, Netris, ToR Management1, and the BMC fixtures. The third vEOS
switch is deferred; its standalone test remains available. Enrollment and
connectivity checks now require only the two ToRs. NICo still owns provisioning
and the BMC gateway. This change does not complete tenant integration.

Built `nico-netris/bmc-cached` on spark2 from parent `082719e5ce05`:

- VM image: `sha256:92ec068ef30e8a335911cf3b4a2c0a7269da7c36f99f7f858dfcd28b75414aa7`.
- ARM64 mock container ID: `b860374b604fdae7fca17643e7d61d78a63c5e8b4dbf6923bfe03cc3f96a3553`.
- Input Docker archive SHA-256: `e8fd8448cc4347643bcde9819af30d93633128be071c5428b7e9e0e98a459ec3`.
- Archive exported read-only from the existing lab BMC's application image;
  account volumes and runtime identity were not exported. No unrelated VM was
  started, stopped, or reconfigured.

The child loads the application during image construction, records its identity,
and marks the deployment offline. A missing container produces a rebuild error;
the launcher uses `--pull=never`. The original library's non-offline mode retains
its explicit pull fallback. BMC fixtures now use the cached image and no longer
wait for NICo's registry. Build input and deployment instructions are in
`bmc-cached/README.md`.

All 76 focused tests passed locally and on spark2, including missing-cache
refusal, cached startup without pulls, and preservation of the existing online
fallback. Controller and BMC stack validation and shell syntax checks passed.
The successful build log is
`~/.local/state/codex-tmux/vm-netris-bmc-cache-build-20261014-v3.log`.

The fresh offline acceptance passed for both host and DPU roles: cached image
identity, authenticated localhost Redfish, and real isolated ForceOff/On target
transitions. There was no registry, NICo controller, DHCP server, or external
egress in the test topology. The test exited 0 and removed its four VMs and
isolated network, confirmed by final inventory. Log:
`~/.local/state/codex-tmux/vm-netris-bmc-offline-20261014-v2.log`.

The restored bridge topology is validated, but full controller/enrollment and
remote DHCP/Redfish checks have not been rerun after this topology change. Prior
switched-topology results above remain historical evidence, not a new bridge
qualification. No Git operations or hardware-backed secrets were used.
