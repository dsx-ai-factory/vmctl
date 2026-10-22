<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# RShim device

Source builds require one preparation step: install Clang and LLD, then run
`just build-rshim-assets` before `vm devices build`, `vm stack build`, or
`vm stack up` compiles this device. This compiles the ARM64 loader from C into
ignored build output; no EFI executable is checked in. The test and analysis
recipes prepare it automatically. See [loader build instructions](bootmedia/loader/README.md).

This directory contains a BlueField-3 register/FIFO model, TMFIFO codec, and
native frontend with stock-daemon discovery, interactive DPU serial login,
managed reset, and bidirectional Ethernet tested in Linux guests. The
boot-stream consumer and managed EFI handoff complete a stock NVIDIA BFB
installation onto the existing virtio disk, including serial login after disk
reboot. All five requested upstream cases and serial recovery without SSH or
networking passed with the runtime built from signed revision `671f211c` and
the acceptance fixture from `8b900d92`. This is functional virtual-platform
RShim support, with the hardware and firmware limits described below. The stack
YAML schema is unchanged.

BMC CD/media boot and RShim boot share one media selection, storage service,
read-only runtime attachment, execution gate and recovery path. Both use
the existing `volumes` catalog. BMC ownership stays in `media_volumes`; device
ownership is immutable metadata beside the shared volume payload. There is no
separate device-media table or `internal/deviceboot` service, and no database
schema changes or new migrations. Boot selections use the existing JSON fields.
The acceptance results below describe the earlier tested revisions; the
schema-50 storage revision has separate regression validation. See
[the architecture and storage design](../../docs/device-lifecycle-design.md#rshim-architecture)
and its [PNG diagram](../../docs/rshim-architecture.png).

The schema-50 follow-up passed a Linux build, full race suites for state,
media, volume, metadata, boot selection, lifecycle, daemon and QEMU, the CLI
version regressions, and affected-package vet on 2026-10-22. Coverage includes
reopening without a migration, ownership after restart, interrupted publication
and deletion, quota and authority checks, and rejecting missing/corrupt metadata.
The five DPF acceptance cases below have not been rerun after this storage change.

The mlx5 fixes landed separately in [PR #275](https://github.com/NVIDIA-dev/vmctl/pull/275).
This branch includes that merge (`15608dff`) and adds no changes under
`devices/mlx5`.

| Requested upstream case | Boot-unification acceptance result |
|---|---|
| `verify node SRIOV device plugin management` | Passed in `hostagent-25` (2,538 seconds). |
| `verify Kubernetes API related variables are propagated correctly` | Passed in `hostagent-25` (58 seconds). |
| `should validate DPUDeployment disruptive upgrade of standard DPUServices with bad configuration` | Passed in `hostagent-25` (234 seconds). |
| `should validate DPUDeployment disruptive upgrade of DPUServiceChain with bad configuration` | Passed in `hostagent-25` (204 seconds). |
| `validate that DMS Pods are upgraded` | Passed in `upgrade-20`; all six baseline and five post-upgrade specs passed. |

`hostagent-25` replayed the checked-in fixture from six fresh VMs and passed
all five selected specs: the four requested core cases and their deployment
readiness prerequisite. It completed four stock BFB installations across two
provisioning cycles and verified four actual host/DPU reboot pairs. All four
application pods were Ready with their requested `net1` or `net2` interface
after the second installation cycle.

`upgrade-20` completed the v25.10.1-to-v26.4.0 workflow. Both stock BFB
installations and actual host/DPU reboot pairs passed. All six baseline cases
passed before authenticated RShim checks required cloud-init status zero on
both installed guests. All five post-upgrade cases then passed. Independent
snapshots verified new pod UIDs and different running image IDs for DMS,
HostAgent, and RShim on both hosts, including the transition from bundled RShim
to its separate container.

`console-release-10` passed authenticated login on both DPUs and verified
11,840 bytes of fragmented output per board. On the first DPU, with networking
disabled, it also verified login after reboot and RShim reset, plus actual
shutdown. A separate read-only RShim login during `hostagent-25` captured a
stalled image download and TCP retransmissions without SSH or guest repairs.

All three workflows exited zero, collected their reports, and removed their
15 VMs. Core and upgrade used fixture `8b900d92` with the `671f211c` runtime;
console used `671f211c`. Revision `8b900d92` changes only five fixture and
documentation files; Go and native-device sources are identical between these
revisions. Both frozen checkouts retained all 2,733 source-file hashes after
testing. The matching client and daemon passed `vm doctor`, including KVM and
vsock. Final collection at 2026-10-21 23:34 UTC confirmed an empty VM
inventory and no managed volumes. These runs needed no live fixture repairs,
manual image imports, pod recreation, or assertion changes.

The subsequent source-only cleanup removed the compiled EFI loader and the
80-byte binary BFB test fixture. A fresh source snapshot contained no EFI files;
`just build-rshim-assets` generated a byte-identical copy of the loader used in
the acceptance runs above. Its SHA-256 is
`b184e89e469eb8aa8e45a60039b09e5b8c7227bc0733342d697d3f886c781924`.
The C loader checks, full RShim race suite, vet, native device build and cached
rebuild passed. The negative BFB probe now generates the same marker bytes
from readable source, with a checksum regression. The only binary added by the
PR is the requested architecture PNG; generated firmware stays out of Git.

All seven [GitHub CI checks](https://github.com/NVIDIA-dev/vmctl/actions/runs/39673245493)
passed for `671f211c` and the [fixture follow-up](https://github.com/NVIDIA-dev/vmctl/actions/runs/39681353284)
`8b900d92`. Linux storage, media, volume, boot-selection, QEMU, CLI,
lifecycle and daemon checks passed, including migration and paused/executing
recovery cases. The full lifecycle and daemon suites passed with race detection
and recovery tests enabled; affected-package vet, the full RShim race suite and
78 fixture regressions also passed. The lifecycle combination took 724.770
seconds with the repository's 30-minute race timeout; an initial wrapper used
Go's default 10-minute limit and expired without an assertion failure.
The full ARM64 application suite also encounters the previously reproduced
`TestThreePortStackBuildAndImageBindings/build` amd64-fixture mismatch; no
assertion or skip was added for it.

Intermediate runs were retained as failures or interruptions. `hostagent-22`
timed out on a service-image download prerequisite. `hostagent-23` exposed a
recovery bug: a forced restart of one VM could cancel an unrelated command's
catalog scan. Regression tests reproduced it, and recovery now yields to the
force owner while preserving caller cancellation and cleanup failures.
`upgrade-17` stopped on a terminal BFB download reset. In `upgrade-18`,
`upgrade-19` and the second cycle of `hostagent-24`, application sandboxes
started through Flannel and lacked their required Multus secondary interfaces.
The fixture now installs the released Multus configuration before first boot,
as described below; regressions cover both DPF profiles. These attempts were
collected and cleaned up; they were not repaired in place to obtain passing
results. Public image-download reliability remains a fixture concern.

Earlier combined runs `hostagent-19` and `upgrade-14` passed before storage
unification. The subsequent clean runs `hostagent-20` and `upgrade-15`, without
the mlx5 fixes, completed BFB installation and real host/DPU reboots but
repeatedly hit `ENOSPC` creating the mlx5 bridge FDB table. They were interrupted
at this provisioning prerequisite, and all 12 VMs and managed media were removed.
Subsequent runs inherited #275 from `main`; this PR does not add mlx5 changes.

The first acceptance target is DPF HostAgent provisioning and its dependent
upstream tests. The eventual target is replacing the NICo example's repository
disk-image BFB workaround with an unmodified NVIDIA BFB and its installation
flow. Those are separate milestones: implementing the host RShim registers
alone does not establish that BlueField firmware can boot on the virtual DPU.

`hostagent-17` completed both stock BFB installations and verified both real
external reboots without manual image-cache imports. Its API-variable failure
was an observed `FailedScheduling: Insufficient cpu` on the replacement
provisioning controller; its temporary five-vCPU management allocation was
insufficient for rolling updates. The checked-in fixture retains eight vCPUs.
All six VMs were removed after collection.

`hostagent-15` completed two installation cycles and the external reboots.
Deployment setup then stalled because DPF's NAD controller always selected
`interface_type: dpdk`, while this fixture uses kernel OVS. Authenticated RShim
login showed actual SF link-up events and OVS rejecting the DPDK port type.
The fixture now installs `hostagent/ovs-cni.py` in a separate plugin directory
selected through the released Multus chart's `binDir` value. It translates only
the port type for `br-sfc` and `br-hbn`, then invokes the unchanged released OVS
CNI binary. Device allocation, network namespaces, IPAM, chaining, plugin
results, and failure exits remain real. The adapter does not mark resources
ready. Multus's [released plugin search implementation](https://github.com/k8snetworkplumbingwg/multus-cni/blob/v3.9.3/pkg/multus/multus.go)
searches this directory before the original CNI path. Regression tests verify
the narrow translation and preservation of the plugin's output and failures;
the deployment readiness predecessor passed in `hostagent-18`, with both DPUs
Ready and all 26 pods running. Both disruptive cases subsequently passed.
This exercises kernel OVS;
the physical DOCA/DPDK datapath remains outside this fixture's coverage.

The fixture installs the released chart's `00-multus.conf` before first boot.
[Containerd selects the first CNI configuration in filename order](https://github.com/containerd/go-cni/blob/v1.1.12/opts.go#L180-L250).
Without this ordering, an application can start through Flannel before Multus
arrives and permanently lack its requested secondary interface. The
[released Multus entrypoint](https://github.com/k8snetworkplumbingwg/multus-cni/blob/v3.9.3/images/entrypoint.sh#L189-L204)
still installs the real plugin and kubeconfig and replaces the initial file with
the same chart configuration. Both DPF profiles retain their released images,
delegates and service assertions; no pod or resource status is patched ready.
Regression tests exercise the installer hook and default-network ordering.

`hostagent-18` also exposed a host bridge configuration conflict after its
second installation cycle. The fixture's `rshim-uplink` Netplan ID and DPF's
MTU entry under the actual interface name generated competing networkd files.
After reboot, the MTU-only file won and the egress interface was no longer a
bridge member. `hostagent/host-bridge.py` now uses the kernel interface name for
both the Netplan ID and match. A regression runs the real Netplan generator
with DPF's MTU update and checks the resulting bridge binding. Applying this
configuration restored both host routes and allowed both DPUs to join.
This completed run includes that live fixture correction and one checksum-verified
import of the unchanged public Multus image after repeated registry connection
resets; it is not an untouched replay of the final fixture.
Its Ginkgo suite succeeded with all five selected specs passing (the four
requested core cases plus their readiness predecessor). Four actual external
reboots were verified across the two provisioning cycles. All six VMs were
removed after collection.

`upgrade-10` completed both stock installations and reached `Rebooting`.
Its pre-reboot cloud-init wait then timed out. The v25.10 controller configures
host VF networking only after external reboot acknowledgement, while its
bootstrap service waits for an address on `br-comm-ch`. Waiting for cloud-final
before acknowledging the reboot therefore blocked that network setup.
The fixture now validates the installed cloud-config, required executables,
and each enabled bootstrap service before the real reboot. It still verifies
changed host and DPU boot IDs before acknowledging the request. After the
unmodified old baseline tests pass, both DPUs must return cloud-init status zero
through authenticated RShim login before the fixture takes its healthy DMS
snapshot or runs Helm upgrade. Regression tests reproduce the circular wait
and reject either board's failed final validation. All six `upgrade-10` VMs
were removed; this failed run does not qualify the DMS upgrade case.

`upgrade-11` verified both actual external reboots and registered both DPUs.
Its baseline then stalled on service chains: the old upgrade input referenced
an absent `uplink=p0` interface, and its generic hello-world Deployment ignored
DPF's `serviceDaemonSet` placement, labels, and network attachments. The fixture
now supplies a real physical-uplink `DPUServiceInterface` and selects the
upstream DaemonSet test chart already published in the disposable registry.
It preserves the old profile's nginx image. The chart is a static test workload;
the DPF operator and DMS still undergo the actual v25.10.1-to-v26.4.0 upgrade.
The corrected chart was rendered and its labels, annotations, and unchanged
image checked before server-side validation. Live correction of the failed
baseline created revisions held behind its existing unhealthy rollout, so the
run was stopped and all six VMs removed. It does not qualify the upgrade.
It also used checksum-verified cache imports of the original v25.10.1 SFC image
on both DPUs after repeated registry download errors.

`upgrade-12` then passed all six original baseline tests with the corrected
inputs, without live fixture repairs or image-cache imports. Both real host
and DPU reboots were verified. The workflow stopped before cloud-init
validation or Helm upgrade because its report helper counted a skipped
`get DPUCluster client` in another context as a duplicate of the passing case.
The helper now ignores skipped report entries; required cases must still
execute and pass exactly once. Six new regression tests reject missing,
skipped-only, failed, and duplicate executed cases, and the corrected helper
accepts the original saved baseline report. All six VMs were removed. A fresh
run then reached the remaining upgrade stages.

`upgrade-13` passed all six baseline tests, verified both actual host/DPU
reboots, and required successful cloud-init exit status on both DPUs through
authenticated RShim login. Its healthy DMS snapshot passed independent
validation, and Helm completed the v25.10.1-to-v26.4.0 operator upgrade.
The current upstream test binary then panicked before executing any validation
case because `NETUTILS_IMAGE` was absent. The upgrade launcher now supplies the
same pinned test image as the core launcher. Two regressions execute those
actual guest launch blocks with command boundaries replaced; the upgrade
regression reproduced the missing-variable failure before the fix. A separate
initialization-only check of the pinned upstream binary failed without the
variable and succeeded with it. That check runs no acceptance tests.
All six VMs were removed. The corrected fresh run `upgrade-14` subsequently
completed all baseline and upgrade checks.

The `upgrade-13` baseline needed two recorded setup recoveries. Repeated public
registry connection resets were handled by importing the unchanged Multus and
v25.10.1 DPF images on both DPUs, verifying their original digests and archive
checksum. The two application pods had already started before Multus became
available: their requested `app-iface` attachments were absent and their
network-status annotations empty. The released
[Multus entrypoint](https://github.com/k8snetworkplumbingwg/multus-cni/blob/v3.9.3/images/entrypoint.sh)
installs its host configuration after the container starts. Recreating only
those two baseline pods through Kubernetes restored service-chain readiness
and allowed the original baseline tests to pass. Resource status and maintenance
labels were not patched. The fixture does not yet automatically prevent this
CNI startup ordering gap, so this run is not an unattended replay.

The 68 fixture regression tests, six report-helper regressions, and two launcher
environment regressions passed on Linux ARM64 after these corrections, including
the bridge regression and the two upgrade-input regressions.

## Current implementation

- `model/`: bounded boot (512 words) and TMFIFO (256 words per direction)
  queues; occupancy status; little-endian register accesses; scratchpads;
  log semaphore and scratch-buffer encoding; asynchronous reset requests with
  explicit completion; session invalidation on reset/disconnect. Queue words
  are 64 bits. Partial transfers retain the unaccepted suffix at the caller.
- `tmfifo/`: the packed 8-byte console/network/control header, network-order
  payload lengths, checksums (including legacy zero checksum), word padding,
  and bounded incremental decoding. Malformed streams require a reset before
  decoding resumes.
- `bootstream/`: bounded, streaming CRC validation and indexing of BFB 1.0–1.2
  records, including alignment padding and declared following-image presence.
  The boot parser also accepts up to 1 MiB of appended `bf.cfg` text and at
  most seven FIFO padding bytes, while rejecting binary/rootfs tails.
  It rejects truncation and resource-limit violations. This validates framing;
  it does not authenticate firmware or make it bootable. The boot FIFO consumer
  uses it before constructing one-time boot media. Race tests and a 10-second fuzz run (~27 million inputs)
  passed on Linux ARM64.
- `bootmedia/`: bounded extraction of the ARM64 EFI kernel and compressed
  initramfs, preserving their contents in device-owned EFI boot media. Optional
  `bf.cfg` is delivered as `/etc/bf.cfg` in an appended initramfs archive; it is
  interpreted only by the guest installer. This virtual-platform handoff does
  not implement the physical BlueField boot FIFO sysfs driver. The
  adapter supplies the virtual UART command line; it does not execute or
  authenticate BlueField ROM/ATF firmware.
- `frontend/`: translation of register errors into an all-ones unavailable
  read plus a diagnostic returned once to the native event boundary. A terminal
  protocol fault requires recreating the attachment. The model never drains
  boot data without a consumer and never fabricates installation success.
- `main.go`: native ABI 2 registration with a BF3 `15b3:c2d4`
  revision 0 DMA-controller function (`0801`), an 8 MiB BAR, and a non-PCI `chip` attachment. These are
  connected to the managed lifecycle, boot-media adapter, and bounded transport
  workers. Full BlueField SoC firmware execution remains unsupported.

The DMA-controller PCI class follows NVIDIA's
[host installation documentation](https://docs.nvidia.com/networking/display/bluefieldbsp492/deploying%2Bbluefield%2Bsoftware%2Busing%2Bbfb%2Bfrom%2Bhost).
It also lets the released `bfb-install` exclude RShim when counting sibling
Ethernet ports. The initial generic-peripheral class incorrectly counted
RShim as another NIC; the descriptor regression reproduces that mismatch.

The initial model accepts aligned 4/8-byte ordinary reads and scratchpad
writes. FIFO accesses and control writes require 8 bytes; split dword FIFO
operations are explicitly unsupported. Manufacturing OPN reads return an empty
value (the daemon renders `N/A`); Secure Boot status is not invented. Uptime
currently measures this model instance's lifetime. Normal eMMC-mode reset uses
the managed chip restart service. Boot-stream reset powers the chip off and
starts a bounded, cancellable consumer; boot-swap reset remains unsupported. Reset-disable sequencing, watchdogs, indirect SoC access, persistence
across host VM restart, and firmware boot remain open.

The released installer's normal-mode preparation (`SWINT2` after clearing
scratchpad-2 bits 2, 6 and 7) is accepted as an idempotent notification to the
managed boot consumer. Other software-interrupt commands and deferred firmware
operations remain unsupported; no physical DPU interrupt is claimed.
During a BFB boot, bounded parsing relays the stock installer's actual
timestamped INFO/WARN/ERROR serial lines into the scratch log, preserving
severity and all console bytes. Partial, binary and oversized lines cannot
produce completion messages. The relay stops after the observed `Rebooting...`
line. It does not infer installation success from FIFO drain or elapsed time.

The virtual UART also accepts explicitly framed guest log records:
`ESC ] 777;vmctl-rshim;<severity>;<base64-message> BEL`, with severity 0–3
and a maximum of 900 printable ASCII message bytes. Malformed records produce
a diagnostic; all serial bytes remain available to the console. This carries
guest-written messages, just as physical `bfrshlog` does; it does not
authenticate their contents or infer OS readiness from a running VM.
The HostAgent fixture binds its UART writer over `bfrshlog` only inside
`bfup.service`'s mount namespace. The original installed `bfup` decides when to
emit its boot notifications, and both stock scripts remain unchanged on disk.
A regression reproduces the previously missing notification outside a BFB
installer session. All RShim Linux race tests and static checks pass with the
transport. In `upgrade-7`, the installed stock `bfup` emitted both `Linux up`
and `DPU is ready`, and DMS progressed to its external reboot request.
That run later stopped on a cloud-init error; it does not qualify the upgrade.

The console fixture has demonstrated authenticated login, live boot output,
guest reboot, and RShim `SW_RESET` followed by another login through the real
`/dev/rshimN/console`. It masks SSH and networkd and takes every DPU interface
down before rebooting. Two boards are checked independently. The fixture creates
a disposable password-authenticated account only inside its test guests.

For interactive recovery, run `sudo screen /dev/rshim0/console` on the host
where the stock RShim daemon runs. Use the DPU's normal login credentials;
the DPU must run a serial getty on `ttyAMA0`. Detach with Ctrl-A, D. This path
does not require a DPU IP address or SSH. It shares the managed serial stream,
so close any existing `vm machine console` session before using it.

Run portable component tests from the repository root:

```sh
go -C devices/rshim test -race ./model ./tmfifo ./frontend
go -C devices/rshim test ./tmfifo -run '^$' -fuzz FuzzDecoder -fuzztime 10s
```

The fixture's Python regressions run without starting VMs:

```sh
for test in devices/rshim/standalone/*-test.py devices/rshim/standalone/hostagent/*-test.py; do
  python3 "$test" || exit
done
```

Native registration additionally requires the Linux SDK and a C compiler:

```sh
go -C devices/rshim test -race ./...
vm devices build ./devices/rshim --tag localhost/rshim:dev
```

The initial implementation review on 2026-10-19 ran the portable race tests and a
10-second decoder fuzz run (about 1.5 million inputs) successfully on macOS.
Native tests could not build there because the existing SDK uses Linux
`TUNGETFEATURES`; a cgo-disabled Linux cross-build also lacks the SDK's
`storeBAR32` implementation. On the user-authorized disposable ARM64 EC2 host,
all four packages subsequently passed `go test -race ./...` (21 test entries,
including native descriptor registration) and `go vet ./...` with Go 1.26.7.
Subsequent integration results are recorded below. All current RShim
packages also passed their Linux ARM64 race tests.

The [standalone fixture](standalone/vm.yaml) runs two independent boards and
builds the unmodified pinned upstream daemon inside the host guest. It checks
real character devices, PCI identity, TMFIFO interface creation, scratchpad
isolation, and persistence across daemon restart. It saves JSON observations
and the daemon journal, and removes its VMs even on failure:

```sh
bash devices/rshim/standalone/test.sh /tmp/rshim-discovery-results
```

Run this only on an appropriately prepared disposable ARM64 KVM test host with
the native-device frontend and `library/ubuntu-26.04-arm64:latest` installed.
The fixture's separate PCI slots test discovery; mlx5 sibling-function matching
is covered by the additional `RSHIM_TOPOLOGY=siblings` fixture. Interface
creation does not establish packet delivery.

Pass an optional second argument containing the unmodified `/usr/sbin/rshim`
binary extracted from the pinned ARM64 hostdriver image below to additionally
test the released daemon. The fixture verifies its SHA-256 before running it:

```sh
RSHIM_TOPOLOGY=siblings bash devices/rshim/standalone/test.sh \
  /tmp/rshim-siblings-results /path/to/extracted/rshim
```

The isolated two-board fixture passed on 2026-10-19 with both the pinned
upstream source build and the released DPF 26.4 binary. Both created real
`boot`, `console`, `misc`, and `rshim` character devices, exposed the expected
PCI identities, created host TMFIFO interfaces, and preserved distinct
scratchpad values across daemon restart. The sibling fixture subsequently passed
the same checks for RShim at `0000:08:00.2` / `0000:09:00.2`, alongside mlx5 PFs
at function `.0`; each PF reported two available VFs. A separate read-only
guest PCI check verified first-VF offset 8 and stride 1 on both PFs, reserving
function `.2` for RShim. This checks advertised routing, not live VF traffic.
Test VMs were removed afterward.
The sibling run's native log contains PCI/VF slot warnings and retrying device
peer connection warnings. Those logs are retained; peer connectivity and VF
packet forwarding are not qualified by the successful discovery assertions.
No console bytes, Ethernet packets, or boot payload were delivered to a DPU
in this test. Results are retained on the authorized test host under
`/home/ubuntu/rshim-test-results/discovery-2` and
`/home/ubuntu/rshim-test-results/siblings-1`.

## Console and Ethernet validation

On the authorized ARM64 EC2 host, `standalone/console-test.sh` passed with the
unmodified upstream daemon: two independent serial logins, SSH and networking
disabled, guest reboot, and reset initiated through `/dev/rshim0/misc`. The
separate network fixture passed bidirectional IPv4, link-local IPv6, and
1500-byte packets through both boards, with zero packet loss in each five-packet
probe. All fixture VMs and networks were removed afterward. These results are
component integration gates, not the five DPF acceptance tests.

```sh
bash devices/rshim/standalone/console-test.sh /tmp/rshim-console-results
bash devices/rshim/standalone/network-test.sh /tmp/rshim-network-results
```

Both fixtures also passed with the exact DPF 26.4 RShim binary, supplied as an
optional second argument and verified by SHA-256. The release network run also
passed packet delivery after a daemon restart, with host `fe80::1` and DPU
`fe80::2` matching HostAgent's link-local addressing. Release artifacts are in
`network-release-1` and `console-release-1` alongside the source-built runs. Artifacts from the source-built runs are in
`/home/ubuntu/rshim-test-results/console-3` and
`/home/ubuntu/rshim-test-results/network-1` on the disposable host; local copies
are retained under the ignored `build/rshim-validation/` directory.

The strengthened `console-release-3` run also checked each board's distinct
identity and confirmed `INFO[MISC]: System Off` after real guest shutdown.
The console reader remains active while shutdown runs so bounded serial queues
can drain. Both boards passed; the fixture removed all VMs afterward.

An unattended-console regression was found during the HostAgent fixture's
initial shutdown: filling the console queue could block QEMU's PL011 write
while it held its main lock, freezing guest execution and QMP. Serial output
now keeps the newest 64 KiB of queued data, dropping the oldest unsent bytes
with an overrun warning. Partially transmitted frames remain intact.
Ethernet and control queues retain backpressure.
Device state observations have a bounded deadline, and QMP cancellation closes
blocked connections. Tests cover an unread 2 MiB UART burst, recovery of the
latest login prompt, valid subsequent control frames, and power control after
a stalled observation. These fixes are separate from DPF acceptance results.

The subsequent `console-release-5` run passed with the byte-counted backlog:
both boards retained an exact 11,840-byte UART payload written one byte at a
time and accepted serial login. Board A additionally passed SSH/network-disabled
recovery, guest reboot, RShim reset and observed shutdown. All three fixture VMs
were removed. A failed preceding probe (`console-release-4`) retained the whole
payload but its test parser miscounted Ubuntu's OSC-prefixed first line; the
corrected parser has three checks for complete, damaged and echoed output.

`console-release-6` repeated those assertions with the latest daemon and the
SDK-declared console/power capabilities, using the original stack schema.
Both 11,840-byte payloads and logins passed. Board A passed SSH/network-disabled
reboot, RShim reset, another login, and observed `System Off`. All three VMs
were removed. Collection could not copy the stopped board's runtime log because
its runtime record had already been cleared; the serial and assertion evidence
was retained. The collector now tolerates an absent runtime record, with a
regression that also verifies cleanup and preservation of the original exit code.

The official BFB `bf-bundle-3.4.0-92_26.04_ubuntu-24.04_64k_prod.bfb`
(1,556,838,472 bytes) has SHA-256
`691173d8fa6926f79549683ce885347fdf0eee686b3eb54bd176af7b078bf8d1`.
The bounded parser validated all 49 records and CRCs. Read-only inspection found
an LZMA-compressed ARM64 EFI kernel and gzip initramfs; its stock installer uses
BlueField boot-control/TMFIFO drivers and defaults to eMMC or NVMe storage.
Parsing this image does not establish installation on the virtual platform.

`standalone/boot-test.sh` sends that complete image through the released daemon's
real `/dev/rshim0/boot`, captures `/dev/rshim0/console`, and cleans up both VMs.
The first run (`boot-release-1`) transferred all 1,556,838,472 bytes in 543 seconds
and booted the genuine `6.8.0-1022-bluefield-64k` kernel. Its EFI initramfs read
failed with `EFI_BAD_BUFFER_SIZE`, followed by a root-filesystem panic. That run
did not pass the kernel-and-initramfs gate. The EFI adapter now provides bounded
`LoadFile2` reads. Run `boot-release-3` passed: the released daemon transferred
the entire BFB in 610 seconds after rejecting a malformed upload on the same
attachment. The genuine kernel loaded its initramfs, systemd ran, and NVIDIA's
stock `install-ubuntu.service` started. The installer then waited for its default
`/dev/mmcblk0`, which the virtual platform does not expose. This is a successful
kernel/initramfs gate, not a completed OS installation. Both VMs were removed.

The activation probe uses the existing virtio disk through guest `bf.cfg`
settings, with no stack-schema extension. Its disposable target image has a
32 GiB disk built by the managed image workflow. The supplied probe config
disables physical firmware updates and creates a public test-only serial login;
never use those credentials in production. Run the installation/console probe:

```sh
vm image build -t rshim/target:latest /absolute/path/to/devices/rshim/standalone/images/target/build
bash devices/rshim/standalone/dms-probe.sh /tmp/rshim-dms-activation \
  /path/to/hostdriver.tar /path/to/extracted/rshim /path/to/official.bfb activate
```

`dms-activate-1` confirmed DMS selected the expected sibling PCI function and
invoked its shipped `bfb-install`, but exposed an unsupported SWINT2 preparation
write before transfer. The matching regression failed before the fix and passed
afterward; all RShim race tests and static checks passed. Console selection
follows PCI identity because enumeration
order can map the first board to `rshim1`.

`dms-activate-2` completed the unmodified released DMS/`bfb-install` flow on
2026-10-19. The official BFB and appended config traversed the real boot device;
the stock installer received `/etc/bf.cfg`, partitioned `/dev/vda`, installed
Ubuntu, and emitted its actual completion/reboot messages through the RShim
scratch log. DMS returned the completed installer output in 874 seconds, within
its 900-second command limit. The DPU then booted from `/dev/vda2` into Ubuntu
24.04.4 with `6.8.0-1022-bluefield-64k`. Authenticated serial checks verified the
root disk, OS and board identity, disabled SSH and all network interfaces, then
performed a fresh login and another command through RShim. This standalone run
validates OS installation and console recovery; current HostAgent results are
listed in the acceptance table above. Physical firmware updates remain outside
the virtual platform's coverage.

`dms-activate-3` repeated the full flow unattended with the corrected `0801`
PCI class and one-descriptor console check. DMS returned `activate_ok` after
860 seconds. The installed-disk login, OS/kernel/identity assertions and a
subsequent serial command after disabling SSH and all network interfaces passed.
The harness exited successfully and removed all three VMs. Its local evidence
is under `build/rshim-validation/dms-activate-3`; the diagnostic DMS timeout was
1800 seconds, while the observed activation remained below HostAgent's unchanged
900-second limit.

The console check uses one read/write descriptor because the released daemon
permits only one console opener. Its regression covers Bash terminal controls
around command output without accepting the echoed command as success:

```sh
python3 devices/rshim/standalone/activation-console-test.py
```

The separate [HostAgent topology](standalone/hostagent/vm.yaml) uses two actual
host/DPU pairs, the existing mlx5 direct fabric frontend, and two isolated
TMFIFO links. Its node image, Kubernetes control planes, upstream PCI discovery,
DPF operator and two three-container DMS pods have started successfully. The
unchanged DPF runner exercises two DPU nodes with provisioning enabled. The
acceptance table above distinguishes completed test cases from setup checks.

The control-plane image pins Kubernetes v1.34.0 because the unchanged DPF
cluster prerequisite checks that exact version. Test workloads are built from
the pinned upstream source and served by a TLS registry on the management VM's
private interface. The generated flavor installs its public certificate through
`bf.cfg`. This registry and its storage disappear with the management VM.

```sh
bash devices/rshim/standalone/hostagent/build-node.sh management
bash devices/rshim/standalone/hostagent/build-node.sh control-plane
examples/dpf/test-configs/build-runner.sh /tmp/rshim-dpf-runner
examples/dpf/test-configs/build-images.sh /tmp/rshim-dpf-runner /tmp/rshim-dpf-images
vm stack up -f devices/rshim/standalone/hostagent/vm.yaml
bash devices/rshim/standalone/hostagent/unattended-console.sh
bash devices/rshim/standalone/hostagent/bootstrap.sh
bash devices/rshim/standalone/hostagent/configure.sh /tmp/rshim-dpf-images
bash devices/rshim/standalone/hostagent/run-core.sh /tmp/rshim-dpf-runner all /tmp/rshim-reboot-results
# Collect reports, then remove the entire topology, including after failures.
vm stack down --force -f devices/rshim/standalone/hostagent/vm.yaml
```

Host Multus preserves the existing Flannel primary-network name and plugins.
The initial chart default created a second IPAM allocation pool and duplicate
pod addresses, preventing controller API access. The repaired fixture keeps
existing allocations in the same pool; `hostagent/host-cni-test.py` covers this
identity requirement. Failures in these setup prerequisites do not count as
executed or passing DPF cases.

The runner enables upstream cleanup of stale test resources before setup and
retains suite resources afterward for diagnostics. Its initial setup expects
11 system services, before creating the three per-cluster services. The `all` group selects the
four core acceptance cases plus the ordered deployment-readiness predecessor;
the separate DPF upgrade case uses its own previous-release setup and validation.
The static API has a real TCP-forwarding pod because the upstream test runner's
tunnel monitor does not handle a direct static-cluster connection. The forwarder
preserves end-to-end API TLS and uses the existing cluster credentials.
Host `br-dpu` bridges carry the actual egress route required by HostAgent.
After checking the initial target image's readiness, bootstrap removes its
NoCloud drive with `vm machine detach-config-drive`. Cloud-init reads that
external seed after the installed DPF seed and would otherwise replace DPF's
user-data. The disposable flavor also creates the same public `rshimdebug`
console account as the standalone installation probe, before cloud-init runs.
Never use this fixture's credentials in production.

The virtual platform settings are installed by `bfb_custom_action1` before
the first disk boot, as well as by DPF's normal cloud-init files. This makes
the TMFIFO interface name available during bootstrap and selects kernel DMFS
before enabling switchdev. The physical-board `ib_umad` module hook is replaced
with a normal module load; a checked systemd service performs the virtual NIC
configuration. The flavor uses the modeled 63-SF, 228-vector PCI profile.
`hostagent/platform-config-test.py` exercises early file installation and the
steering transition, including rejecting an unsupported active mode. It also
checks the previous-release registry listener and preserves the current-release
operator profile.

The fixture selects DPF's external reboot method. Its helper accepts requests
only for `worker1` and `worker2`, power-cycles the paired VMs through `vm`, and
requires a changed host boot ID, a new DPU runtime generation and a newer DPU
agent startup time before clearing the documented reboot-request annotation.
It never writes DPF status. The DPU agent uses its supported boot-ID detection
option because the mlx5 model does not implement MFT's firmware reset status
registers. This is a virtual-platform setting; upstream tests remain unchanged.
The runner supervises the helper and retains its reboot evidence separately.
For `SystemLevelReset`, the helper waits for the agent's actual shutdown before
restarting either VM. The controller's reboot annotation can arrive before the
agent's delayed shutdown completes. The older release is stopped gracefully
after its serial boot-ID and cloud-init checks.

The `hostagent-2` diagnostic run completed both official BFB installations
through the released HostAgent/DMS flow and booted both installed disks. This
run exposed the stale-seed issue during DPU agent startup; it does not qualify
HostAgent readiness or any DPF acceptance case. Installer output and serial
logs are retained with that run's failed upstream setup reports.

The subsequent `hostagent-4` run completed both installations in the released
DMS activation window, registered both DPU agents and verified both external
host/DPU reboots. Cluster configuration and the selected acceptance cases are
not qualified: Linux bridge attachment failed because its 2^20-index FDB
exceeded the mlx5 model's advertised 2^16-index range. The earlier combined implementation added support for
the sparse bridge range while retaining its 4096 active-rule limit. That mlx5
fix and its regression are excluded from this PR.
Diagnostics exposed two additional issues: small UART reads
reduced a frame-counted console backlog below its intended byte capacity, and
small FAT writes repeatedly rewrote allocation metadata during boot-media
creation. The fixes use a 64 KiB byte ring for serial output and an 8 MiB write
buffer for each EFI payload. Both regressions fail against the prior code.

The `hostagent-6` run subsequently completed both official installations within
the DMS activation window, registered both agents, and verified both external
host/DPU reboots. Unread serial output remained bounded without blocking either
DPU, and serial login worked on the installed OS. Cluster configuration was
still blocked: the Linux bridge requests `reformat_en` when creating its FDB
tables, which the model rejected before installing any forwarding rules. The
separate mlx5 regression exercised that flag, ordinary forwarding through the
table, and rejection of unsupported edit actions. The run was interrupted after diagnosis;
its reports and logs were retained and all six VMs removed. None of the five
DPF cases passed in this run.

The fresh two-VM `bridge-smoke-5` fixture passed on ARM64 with Ubuntu kernel
7.0.0-34: direct VF traffic, native Linux-bridge attachment, learned FDB entries
reported as offloaded, and bidirectional unfragmented 1500-byte IPv4 packets
with zero loss. Both VMs were removed afterward. This covers untagged traffic;
the kernel still warns that VLAN insertion is unsupported. It does not qualify
the stock BFB's 6.8 kernel or DPF readiness. The dedicated mlx5 bridge smoke
fixture is excluded from this PR; the recorded runs used the earlier combined
implementation.

`hostagent-7` exposed a second-PF interaction missing from that initial smoke
test: both PFs reported the same system-image GUID despite owning independent
FDBs. With both PFs in switchdev, the installed DOCA 26.04 driver (based on
Linux 6.18-rc4, running on the BFB's 6.8 kernel) sent bridge callbacks to the
other PF's empty bridge state and rejected attachment. Removing PF1 temporarily
confirmed the cause, but that intervention does not qualify an acceptance run.
The separate mlx5 fix derives a distinct switch GUID for each PF from the
persisted device identity. Its native ABI regression checks distinct GUIDs,
persistence through reset and reattachment, and shared VPD.
The strengthened guest fixture enables both PFs: `bridge-smoke-6` reproduced
the rejection and `bridge-smoke-7` passed bidirectional 1500-byte IPv4 traffic
and learned offloaded MACs. All mlx5 race tests and static checks passed.
All fixture VMs were removed afterward.

The same core run failed to verify the other host/DPU pair's external reboot;
its retained diagnostics show host command failures and DPU serial output
ending during initramfs handoff. The reboot helper now records transport stderr
instead of losing it behind an exit code. Eight helper tests cover evidence
and diagnostic handling. None of the five DPF cases passed in this run;
the shutdown-ordering correction and later live results are described below.

In `hostagent-8`, both installations completed and the first DPU reached
`Ready` with `Operational=True` after its external reboot. The second DPU's
console stopped during initramfs handoff, before mounting the root filesystem.
Host SSH had recovered; the helper's retained transport error was stale.
The interrupted suite reported zero passes and one prerequisite failure.
A later diagnostic restart reached the installed OS login prompt, but does
not qualify the failed run. Logs were retained and all six VMs removed.
The reboot helper now waits for the agent's shutdown and clears recovered
transport errors while recording the remaining boot evidence. Twelve tests
pass, including regressions that fail with the earlier behavior. Subsequent
`hostagent-9` and `hostagent-11` runs verified both reboots with this correction.

`hostagent-9` completed both installations, verified both external reboots
without manual power intervention, and reached `Ready` and `Operational=True`
on both DPUs. Its system-service prerequisite remained blocked, and diagnosis
also found both Kubernetes nodes and Flannel endpoints advertising their
per-VM private address `10.0.2.15`. The run was interrupted with zero passes.
The fixture now installs each board's unique admin address as kubelet's
`--node-ip`. It uses the released networking chart's `--iface-can-reach`
setting to select the shared admin network for Flannel. The original chart
archives are checksum-pinned; the fixture selects Flannel arguments and the
Multus plugin search directory through chart values. Templates and container
images remain those of the release. These are
test-profile settings, with no new stack schema fields.
Applying these settings to the interrupted run produced distinct Kubernetes
and Flannel addresses on both boards, successful Kubernetes exec access, and
five overlay pings in each direction with zero loss. Both SFC controller pods
then reported ready. This diagnostic recovery does not qualify the interrupted
acceptance run. Later fresh runs used the corrected network configuration.

`hostagent-10` stopped during pre-installation preparation when the initial
seed image did not respond to managed graceful shutdown within five minutes.
No DPF case ran; all six VMs were removed. Bootstrap now uses `vm kill` only
for these disposable initial targets before detaching their NoCloud drives.
The installer will replace their disks. A command-level regression reproduces
the ignored shutdown and verifies that both seeds are detached only while the
targets are off. Installed-DPU reboot verification still waits for actual guest
shutdown and a verified new boot.

The mlx5 checksum warnings exposed a missing receive-completion checksum.
The separate mlx5 captured-packet regression reproduced the mismatch. With
that fix in the earlier combined implementation,
`bridge-smoke-9` passed direct and bridged traffic, including bidirectional
1500-byte IPv4/IPv6 packets, learned offloaded MACs, and no checksum warnings.
All mlx5 Linux ARM64 race tests and static checks passed; both VMs were removed.
This kernel-7.0 bridge gate is separate from the BFB/DPF acceptance run.

`hostagent-11` completed both installations and verified both external reboots
without manual power intervention. Both DPUs joined with distinct node and
Flannel addresses, and every system service became ready. Repeated public
registry connection resets delayed one DPU's SFC image download. An OCI export
from the management guest's cache was transferred over the fixture's admin
network and imported through authenticated RShim serial. Its archive SHA-256
and original image manifest digest were verified; no image or test contents
changed. The temporary file server and archive were removed.
The unchanged runner then passed `verify node SRIOV device plugin management`
and `verify Kubernetes API related variables are propagated correctly`.
The final JSON report confirms both passes. The ordered deployment prerequisite
failed before creating any new DPUSet: the DPUService controller did not trust
the fixture's chart-registry CA. Consequently both requested deployment cases
were skipped, and the suite failed. All six VMs were removed.
The fixture now mounts its public CA into that controller's trust store and
checks a real chart template before provisioning. The released controller image
and test assertions are unchanged. Its command regression passes. Both released
controllers subsequently fetched the probe chart and marked it ready in the
fresh `hostagent-12` and `upgrade-7` fixtures. The deployment fixture created its
DPUSet and completed both BFB installations, but its nodes had already selected
the default HostAgent firmware reset before the upstream suite set the external
reboot label. They stopped and then failed the unsupported physical MFRL reset.
That run was interrupted and cleaned up without qualifying either deployment
case. Bootstrap now sets the supported external-reboot labels before discovery,
and configuration waits for both HostAgents to register their nodes, then
rejects any other reboot method before provisioning starts. An explicit list
poll avoids the immediate NotFound error observed with `kubectl wait --for=create`
in `hostagent-16`. Ordering, delayed-registration, timeout, and API-error
regressions pass. The completed `hostagent-18` run used this reboot ordering.

```sh
bash devices/rshim/standalone/boot-test.sh /tmp/rshim-boot-results \
  /path/to/extracted/rshim /path/to/official.bfb
```

Race tests cover authorization/revocation, exclusive console leases,
cancellation during blocked input, packet backpressure, large serial frames,
reset/reconnect, and power observations. Focused core tests and static checks
passed on Linux ARM64. The broader lifecycle and stack suites also passed; the
application suite encounters an existing `TestThreePortStackBuildAndImageBindings`
fixture that hardcodes amd64 while its compiler runs on ARM64. An isolated
`git archive` of unchanged commit `7b5cd54f8837858cd67cd541320888fa9de2894a`
reproduced the build subtest's platform-mismatch failure on the same host with
Go 1.26.7; its image subtest passed. The temporary source tree was removed.

The isolated DMS probe used the exact pinned hostdriver image with the flags
from DPF's `hostagent run-dms`. DMS discovered both mlx5 PFs and returned `DPU`
for `/nvidia/mode/config/mode` on `0000:08:00`. It rejected the deliberately
non-bootable, CRC-valid BFB test fixture with `INTEGRITY_FAIL`, before activation.
This confirms that record CRCs alone do not satisfy DMS's image integrity check.
No integrity-check bypass or substituted DMS implementation was used. Probe
artifacts are in `/home/ubuntu/rshim-test-results/dms-probe-2`. The subsequent
`dms-probe-6` run also staged the pinned official BFB and observed DMS report
`Integrity Check File output: true`. That result covers staging and integrity,
not activation or provisioning.

## Lifecycle and transport integration

The existing PCI placement implementation supports sibling functions, and the
guest tests above verify the RShim daemon's identity at `0000:08:00.2` beside
mlx5 PF `0000:08:00.0`. No PCI placement schema extension is needed for this
composition. HostAgent provisioning and live VF traffic remain separate gates.

Each board has its own logical RShim source instance, using the existing stack
binding schema. The device declares its console and power capabilities through
the SDK, preserving the existing `ChipPower.EnsureOn` API:

```yaml
devices:
  rshim:
    build: ./devices/rshim
vms:
  host:
    devices:
      rshim: {source: rshim, port: host, pci_address: '0000:08:00.2'}
  dpu:
    devices:
      rshim: {source: rshim, port: chip}
```

The RShim package declares its chip's managed serial stream with
`ControlConsole()` and its power lifecycle with `ControlPower()`. Existing
packages receive neither capability by default. Stack YAML retains its original
fields and `observe` / `ensure_on` lifecycle values.
The stack validator is unchanged from the base revision. Linux race tests and
static checks pass for the SDK declarations, scoped authorization, console
revocation, lifecycle, boot handoff, and RShim packages. The live
`console-release-6` rerun passed with these declarations and no added YAML grants.

The daemon checks the device epoch, source runtime, target binding, and each
operation's explicit grant or declared device capability. Console IPC uses separate bounded queues so blocked serial
I/O cannot block reset. Console leases are exclusive across RShim and `vm machine console`.
Cancellation closes the stream; authority and runtime generation are rechecked
while connected. Reconnect never replays input. Device code receives no host
paths or socket descriptors. FIFO framing errors are terminal and reported once
at the native event boundary.

Power ownership is declared in the device implementation with
`ControlPower()` before `AttachChip()`. It covers the attached chip's power
and boot lifecycle; it adds no YAML lifecycle values. Existing device packages do not gain
power ownership. The same source, binding and epoch checks apply, including
revocation on stack teardown. Console access requires the independent
`ControlConsole()` declaration, also before `AttachChip()`.
Boot-stream reset receives up to 2 GiB into the device filesystem, validates
BFB records and CRCs, and constructs one-time EFI media. The scoped
`ChipBootController.BootMedia` upload verifies exact length and SHA-256, checks
ownership again at execution, and starts the already powered-off chip. It does
not report guest readiness or installation success. Invalid BFB records leave
the interface available for another upload; staging files are removed on both
success and failure.

`endpoint/` connects TMFIFO console frames to the managed serial stream. Its
optional managed Ethernet uplink carries real frames to a DPU virtio NIC through
an isolated vmctl network (see `standalone/network.yaml`). This is a virtual
platform adapter, not emulation of the DPU-side physical TMFIFO controller. Set
that NIC's MAC to the device's `parameters.peer_mac` (default
`02:00:00:00:00:01`) and give it the DPU interface name `tmfifo_net0`. Bind each
board to its own network. With no network binding, Ethernet frames are dropped
with a diagnostic and serial access remains usable. Peer MAC/VLAN/PXE mutation remains unimplemented and fails explicitly. The public DPF
source's release defaults contain placeholder image names. Inspecting the
published ARM64 DPF system image on 2026-10-19 resolved its DMS image to
`nvcr.io/nvidia/doca/hostdriver:v26.4.0`. The following release artifacts were
downloaded and inspected, without starting their privileged services:

| Artifact | Observed version/digest |
|---|---|
| DPF system, linux/arm64 | `sha256:3fc236c9b2720dfdd13829bc64b10e07e12d4f9104ca3199294b8f285248551a` |
| Hostdriver, linux/arm64 | `sha256:76a0646200c4f9092a5267f6ea82c723f3d609b588c8181155ea9022ee6c9da9` |
| Installed `rshim` package | `2.7.3-0.g17aaf11.2604086` |
| Installed `doca-dms` package | `3.4.0112-1` |
| Installed `mft` package | `4.29.0-131` |

The image reference came from `/etc/dpf-defaults.yaml` in the system image;
package versions came from `dpkg-query` in the pinned hostdriver image. This
identifies the release compatibility target but does not qualify it. The
standalone source-built daemon is a separate, newer upstream test target.

Source inspection of DPF `v26.4.0` confirms the five exact leaf selectors:

| Leaf selector | Required profile/context |
|---|---|
| `verify node SRIOV device plugin management` | Core / RequiresNodes; wait for HostAgent-produced `HostNetworkReady=True` |
| `verify Kubernetes API related variables are propagated correctly` | Core / RequiresNodes; actual HostAgent/DMS pods; not ZeroTrust |
| `should validate DPUDeployment disruptive upgrade of standard DPUServices with bad configuration` | Core / ordered DPUDeployment context; creation prerequisites and host drain |
| `should validate DPUDeployment disruptive upgrade of DPUServiceChain with bad configuration` | Core / ordered DPUDeployment context; creation prerequisites and host drain |
| `validate that DMS Pods are upgraded` | DPF Upgrade validation / RequiresNodes; actual upgrade setup and ordered prerequisites |

The upgrade helper iterates over returned pods without asserting a nonempty
list. In addition to running the unchanged upstream test, acceptance must
independently prove that the expected HostAgent/DMS pods exist on the target
nodes. An empty pod list is not evidence of upgrade coverage. These selectors
are the acceptance selectors. Execution results and remaining gates are
recorded above.

`hostagent/verify-dms-upgrade.py` adds independent evidence checks for snapshots
from both hosts: ready DMS and HostAgent containers, distinct release tags,
replaced pod UIDs and changed running image IDs. It accounts for v25.10.1
running RShim inside DMS and v26.4.0 moving it to a restartable init container,
comparing the image that supplies RShim in each release. Nine local checks and
a read of both live v26.4.0 pods validate the evidence reader; the actual version upgrade remains
unqualified.

The upgrade fixture starts a fresh management cluster with the pinned v25.10.1
operator and its original CRDs. It stages and verifies both source archives:
the old operator uses its own chart, while monitoring and the later upgrade
use the current source. A real-archive regression checks both trees and fails
when only the old release is extracted. It uses that release's unchanged runner for
baseline provisioning, then the v26.4.0 runner for upgrade validation through
the DMS case. The older release has no DPUAgent; its external reboot helper
instead requires changed DPU boot IDs read through authenticated RShim serial
login, in addition to the host boot ID and VM generation. Helper tests
cover both reboot evidence paths and preserve captured guest diagnostics at
the process boundary. Live validation of this baseline remains
pending.

The `upgrade-2` attempt installed the original v25.10.1 operator and passed its
first four setup specs, but its hostdriver image is amd64-only and its BFB
registry has no ARM64 manifest. On this ARM64 fixture, HostAgent failed with
an executable-format error. Guest binfmt support reached the unchanged old
binary but exposed a translator address-space incompatibility in its Go runtime.
The run was stopped, diagnostics retained, and all six VMs removed.

The ARM upgrade fixture now builds a guest-only QEMU 10.2.4 linux-user
translator from checksum-pinned source. Its compatibility patch keeps ordinary
x86 mappings within the default 47-bit window on ARM hosts; fixed mappings,
including vsyscall, retain their semantics. The unmodified translator reproduced
the old HostAgent's `lfstack.push` crash; the patched build passed 30 repeated
starts of the exact released image. A separate disposable probe verified CRI
resolution and execution of the old registry's original amd64 leaf manifest.
All probe VMs were removed. This is fixture runtime preparation, not a change
to the VM hypervisor, upstream DPF binaries, tests, or container layers.

For previous-release bootstrap, `prepare-legacy-runtime.sh` builds inside the
management guest, installs persistent binfmt support on management and both
hosts, and caches the registry's original leaf manifest under its release tag.
It also runs `legacy-cpu-test.sh` before installing the operator. The genuine
v25.10.1 baseline passed in `upgrade-12` and `upgrade-13`. Qualifying the DMS
upgrade additionally requires the original validation cases and independent
before/after running-image checks.

`upgrade-4` passed the before/after address-window regression and 30 starts of
the unchanged old HostAgent. Its upstream baseline then passed four setup
specs but failed while waiting for DPU provisioning: the original BFB registry
pod was in `CrashLoopBackOff`, and HostAgent could not download the generated
configuration. The actual DMS upgrade case did not run. All six VMs were
removed. Subsequent isolated probes exercise serving a file and the registry's
exact startup command; executing `nginx -V` alone is insufficient evidence.

The full `upgrade-5` run identified the registry failure: its host-network
listener bound port 8080, which NFD's metrics service already occupied.
The old operator's supported `provisioningController.registry.port` override
now selects 18080 in the fixture. A regression fails with the default listener
and passes with the override. Applying it to the failed diagnostic run produced
a running, ready registry with no restarts. Both DPUs had already exhausted
their installation retries, so that run was interrupted and all six VMs
removed; it does not qualify the upgrade case. A fresh baseline is required.
The CRI probes also verified that the unchanged registry image serves HTTP
using the same guest-built CPU translator and startup command as the fixture.

`upgrade-6` passed the registry startup and completed both official BFB
installations through the old released DMS. Its serial console reached the
installed OS and cloud-init completed, but DMS kept reporting reboot-in-progress.
The stock `bfup` service calls `bfrshlog`, whose physical-platform sysfs endpoint
is absent in the VM. The new guest log transport above carries those actual
notifications. The run was interrupted before the DMS upgrade case; its result
does not qualify that case. Diagnostics also exposed an old bootstrap script's
interface-renaming race, which requires checking after the boot-log fix.

`upgrade-7` confirmed the guest-log path with the stock `bfup` notifications
and reached the external reboot handler. Authenticated serial login succeeded,
but `cloud-init status --wait` returned 2, and the handler correctly refused
to reboot. The console showed deprecated `chpasswd.list` configuration and a
failed old bootstrap service. All six VMs were removed.
The old-release profile now uses DPF's supported `ubuntu_PASSWORD='!'` setting
to select its `users[].passwd` template branch instead of generating that
deprecated configuration; the independent `rshimdebug` login is preserved.
A service-local query wrapper
waits for udev before the original `mlnx-sf` snapshots interface names. It leaves
the stock bootstrap script, SF creation commands, and utility unchanged.
Regressions verify query ordering, failure propagation, and preservation of the
current-release profile. The old DPF template also interpolates file permissions
without quotes, producing integers where the
[cloud-init schema requires strings](https://raw.githubusercontent.com/canonical/cloud-init/25.3/cloudinit/config/schemas/schema-cloud-config-v1.json).
A guest schema probe reproduced the rejection of bare `0644` and accepted
`"0644"`. The old-release profile quotes these renderer inputs after constructing
the early installation hook; its regression verifies both YAML string values
and the installed octal modes. `upgrade-8` was interrupted after this issue was
identified, and all six VMs were removed. Checking both complete generated
payloads in `upgrade-9` also found the old template's unsupported top-level
`debug` block. The legacy installation hook now removes only that exact block,
preserving every other byte of generated user-data. Unknown or duplicate
variants fail explicitly. Both complete payloads passed schema validation with
the correction; their uncorrected forms failed. That run was interrupted and
all six VMs were removed. `upgrade-10` confirmed installation with the corrected
profile, then exposed the pre-reboot cloud-init deadlock described above.
Cloud-init must return zero on both provisioned boards before the operator
upgrade; failures retain their exit code and detailed serial evidence.
`upgrade-11` verified both real reboots with this corrected ordering.
`upgrade-12` passed all baseline tests with the corrected service-chain inputs;
its report-helper failure and the subsequent rerun are described above.

```sh
bash devices/rshim/standalone/hostagent/build-upgrade-runner.sh /tmp/rshim-dpf-previous
vm stack up -f devices/rshim/standalone/hostagent/vm.yaml
bash devices/rshim/standalone/hostagent/bootstrap.sh /tmp/rshim-dpf-previous
bash devices/rshim/standalone/hostagent/configure.sh /tmp/rshim-dpf-images v25.10.1
bash devices/rshim/standalone/hostagent/run-upgrade.sh \
  /tmp/rshim-dpf-previous/runner /tmp/rshim-dpf-runner /tmp/rshim-upgrade-results
# Collect reports before cleanup, including after failures.
bash devices/rshim/standalone/hostagent/collect.sh /tmp/rshim-upgrade-results/guests
vm stack down --force -f devices/rshim/standalone/hostagent/vm.yaml
```

## Findings

Investigation used DPF v26.4.0, the existing [standalone DPF
example](../../examples/dpf/README.md), and the consolidated
[mlx5 device](../mlx5/README.md).

### HostAgent consumes a hardware-backed RShim interface

DPF's [DMS pod construction][dms-pod] starts `rshim --force --foreground` in a
privileged sidecar, shares `/dev` between containers, and uses host networking.
The intended compatibility target is that stock daemon discovering the modeled
device. Creating ordinary files under `/dev/rshim0` would not exercise this
path.

The upstream [RShim daemon][rshim-source] exposes `boot`, `console`, `rshim`,
and `misc` device files and a virtual network interface. Its PCI backend
recognizes BlueField-2 device ID `0xc2d3` and BlueField-3 IDs `0xc2d4` and
`0xc2d5`; the BlueField-3 register window is 8 MiB. The generation, revision,
register layout, and BAR behavior must be selected together. These observations
come from upstream revision `3635c268efac78e2d62e0e874fb8c9ef3f5bfc0d`;
the exact DPF-shipped daemon is pinned and tested above.

DPF's [RShim query][rshim-query] enumerates `/dev/rshim*`, writes
`DISPLAY_LEVEL 2`, and matches the reported PCI address. It also parses UEFI
Secure Boot status. The RShim function must identify the same board as the mlx5
PF: the existing topology places the host PF at `0000:08:00.0`. Confirm sibling
function placement and matching with the actual daemon before choosing a
binding; a new unrelated PCI slot is not automatically sufficient.

The [reboot handler][reboot] uses `mlxfwreset` and checks the last RShim log line
for `System Off`. That observation must follow the DPU's actual shutdown state,
not be a fixed string. The existing [power/reset controller][power] establishes
host-reset-to-DPU-power-on behavior, but does not model RShim boot/reset
registers or BlueField firmware reset sequencing.

### TMFIFO is a transport, including on the DPU side

The [HostAgent installation service][host-service] discovers `tmfifo_netN`,
assigns host IPv6 link-local address `fe80::1`, and serves port 11029.
The [DPU agent][dpu-client] contacts `http://[fe80::1%25tmfifo_net0]:11029`;
the expected DPU-side address is `fe80::2`. Network traffic and console traffic
share the RShim FIFO transport, with framing, queue limits, and flow control.

Linux's [BlueField TMFIFO driver][linux-tmfifo] is a platform driver with ACPI
identity `MLNXBF01`, RX/TX MMIO resources, and interrupt requirements; it creates
virtio console/network devices. A host PCI model does not supply that DPU-side
platform interface. Investigate whether the current native device framework can
represent it before committing to a stock DPU-driver design. A development
adapter could test the transport earlier, but would not count as stock-driver
or genuine-BFB compatibility.

### Installation is more than accepting bytes

The [HostAgent install phase][host-install] stages the BFB and configuration via
`dmsc os install`, then invokes `dmsc os activate --no-reboot` and waits for the
DPU agent. It does not directly invoke `bfb-install` in that handler. Capture
the DMS-to-RShim interaction from the selected container image; source inspection
of HostAgent alone does not establish the full register and boot protocol.

The current example [exports the repository DPU image][package-bfb] and its
[firmware installer][raw-installer] writes the selected BFB as a raw disk image.
This is useful Redfish provisioning infrastructure, but it is not execution of
an NVIDIA BFB boot stream. Genuine BFB support also requires a compatible boot
consumer, firmware handoff, memory/platform description, storage, and enough
BlueField platform behavior for the bundled installer and kernel. The required
subset is still unknown. Merely renaming or unpacking a disk image is not the
eventual acceptance target.

## Proposed scope and boundaries

Implement one logical device per host/DPU board, with a host-facing RShim PCI
function and a paired DPU transport/boot endpoint. Keep it separate from mlx5's
packet/firmware implementation while defining a consistent board identity and
reset relationship. Reuse authenticated device peer transport and daemon-owned
state/capabilities where they fit; do not embed VM names, host paths, or direct
hypervisor commands in the device.

The first implementation should cover:

- Stock host-daemon enumeration, register access, ownership negotiation, and
  the selected generation's reset/boot controls.
- Bounded boot FIFO and bidirectional TMFIFO queues, including partial writes,
  framing, backpressure, cancellation, reset, and peer loss.
- Console and status/log behavior derived from board and boot state.
- Host/DPU network transport sufficient for HostAgent/DPUAgent communication.
- A documented DPU boot-consumer boundary and explicit failure when an image
  or platform requirement is unsupported.
- Structured diagnostics preserving operation, attachment ownership, and the
  underlying error. No silently dropped transport errors or fabricated success.

USB RShim, every BlueField generation, hardware throughput, general RDMA,
live migration, and complete SoC emulation are outside the initial scope.
Secure Boot validation is relevant to HostAgent; actual authenticated boot is
not implied by reporting a status value and needs its own evidence.

This proposal adds no stack YAML fields. First attempt composition through the
existing device bindings. Any required multifunction PCI, platform-device,
boot-handoff, or lifecycle API extension needs a separate design review. Any
stack schema change requires the repository author's explicit approval of its
exact shape and compatibility behavior.

## Implementation sequence

1. Pin a BlueField generation, genuine BFB version/checksum, and the RShim/DMS
   versions shipped with DPF. Record the daemon's actual register accesses,
   PCI matching, reset sequence, and boot-stream behavior.
2. Build a small register/FIFO model with unit tests for widths, byte order,
   queue bounds, reset, malformed traffic, and terminal versus retryable errors.
   Prove stock host-daemon enumeration in an isolated host/DPU fixture.
3. Bring up console and bidirectional TMFIFO networking; exercise link loss,
   daemon restart, DPU shutdown, and board isolation with two device instances.
4. Integrate boot consumption and lifecycle control. Decide the DPU platform
   representation based on evidence from the real boot stream and kernel.
   Do not promote a transport-only prototype to firmware compatibility.
5. Enable the DPF HostAgent provisioning profile and collect the acceptance
   evidence below. Keep the Redfish baseline independently runnable.
6. Qualify the selected genuine BFB end to end, then replace the NICo workaround
   in a separate integration change with rollback and reprovisioning coverage.

## Success criteria

Each gate requires logs, exact source/image versions, and machine-readable test
reports where available. Mocked unit tests support these gates but cannot
replace guest execution or upstream DPF tests.

| Gate | Required evidence |
|---|---|
| Device discovery | Unmodified RShim daemon discovers both modeled boards; each PCI identity maps to the correct mlx5 PF; device files survive daemon restart without cross-board state leakage. |
| Transport | Console and bidirectional host/DPU networking work through modeled TMFIFO, including IPv6 link-local access to HostAgent port 11029; bounded queues, disconnect, and reset tests pass. |
| Provisioning | Unmodified HostAgent/DMS installs and activates the chosen payload through RShim; DPUAgent registers; DPU and node readiness are reached without manually patching status conditions. |
| Lifecycle | Real DPU shutdown yields the expected status/log observation; host reboot and DPU restart complete; failed/interrupted installation can be retried without corrupting the other board. |
| DPF acceptance | The five RShim-dependent upstream cases below execute and pass in their required profiles, with zero prerequisite-based skips counted as passes. |
| Genuine BFB / NICo | A pinned, unmodified NVIDIA BFB installs and boots on the modeled DPU, including its DPU-side driver path; NICo discovery and provisioning work without the raw-disk BFB installer workaround. |

The [existing DPF coverage inventory][coverage] identifies five prerequisite gaps:

- Host SR-IOV device-plugin management, including `HostNetworkReady=True`.
- Kubernetes API variable propagation into HostAgent/DMS pods.
- Bad-configuration standard-service disruptive upgrade with host drain.
- Bad-configuration service-chain disruptive upgrade with host drain.
- DMS pod upgrade validation.

RShim is a prerequisite for these cases, not proof that no other blockers exist.
Capture exact test selectors and configuration profiles from the pinned suite
when running them. Preserve failure reports instead of adjusting the tests to
accept a partially modeled device.

## Initial investigation history

On 2026-10-19 an ARM64 EC2 lab host with KVM was prepared for the standalone
DPF example. Updating its installed client and daemon to vmctl main revision
`80d5525d1c4e8df75030a620026b1aafa5963b0e` resolved an embedded SDK module-path
mismatch that prevented building the current mlx5 package. Host readiness,
client/daemon matching, stack validation, and an mlx5 package build succeeded.

That initial documentation investigation stopped after partial image builds.
The implementation and live validation described above followed it and
supersede its findings about untested installation and transport paths. The
example's historical coverage reports remain separate from this implementation's
acceptance results. The table at the start of this document records the current
results and outstanding acceptance gates.

[dms-pod]: https://github.com/NVIDIA/doca-platform/blob/v26.4.0/internal/provisioning/controllers/util/dms/util.go
[rshim-source]: https://github.com/Mellanox/rshim-user-space/tree/3635c268efac78e2d62e0e874fb8c9ef3f5bfc0d
[rshim-query]: https://github.com/NVIDIA/doca-platform/blob/v26.4.0/internal/provisioning/hostagent/util/secureboot.go
[reboot]: https://github.com/NVIDIA/doca-platform/blob/v26.4.0/internal/provisioning/hostagent/phase/reboot/sync.go
[host-service]: https://github.com/NVIDIA/doca-platform/blob/v26.4.0/internal/provisioning/hostagent/service/installation_service.go
[dpu-client]: https://github.com/NVIDIA/doca-platform/blob/v26.4.0/internal/provisioning/dpuagent/client/trustedhost/trustedhost_client.go
[host-install]: https://github.com/NVIDIA/doca-platform/blob/v26.4.0/internal/provisioning/hostagent/phase/install/install.go
[linux-tmfifo]: https://github.com/torvalds/linux/blob/v6.18/drivers/platform/mellanox/mlxbf-tmfifo.c
[power]: ../power_reset_controller/README.md
[package-bfb]: ../../examples/dpf/build-provisioning.sh
[raw-installer]: ../../examples/dpf/src/firmware-installer/main.go
[coverage]: ../../examples/dpf/test-configs/RESULTS.md
