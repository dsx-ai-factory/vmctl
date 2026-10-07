<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Official MFT compatibility

The current workflow uses [device boot parameters](../README.md#device-boot-parameters)
for VF count, SR-IOV enablement, and privilege mode. Firmware queries expose
those values; conflicting guest writes are rejected. Parameter changes restart
all attachments via `vm stack up`. Python 3 with PyYAML is required on the
runner. Historical verification records below describe the earlier mutable
firmware model and do not qualify this parameter-based revision.

The final framework and `VMD.FS()` rebase passed the complete standalone
workflow described below. The device uses a fresh logical-device snapshot;
prototype SQLite state is not automatically migrated.

The subsequent PCI VPD change adds a device-owned serial in snapshot schema 3.
Real guest VPD and reset checks passed on Spark with merged-main runtime
`063ca7ac`. It requires a fresh logical device and a runtime with PCI VPD
support. Full DPF provisioning is a separate acceptance workflow.

The compatibility target is unchanged NVIDIA `flint`, `mlxprivhost`, `mlxconfig`,
and `mlxreg` tools in both client guests. The host and DPU client functions should
expose the hardware management interface. Requests must reach the same logical
device authority through the DPU server attachment. The device owns
configuration persistence outside VM disks. The DPU service queries it and
applies Linux networking policy. Client tools
must not require command wrappers, fabricated sysfs entries, or a second copy
of firmware state.

## Shared boot parameter verification (2026-10-07)

The parameter-based revision passed both `test.sh` and `mft-test.sh` in fresh
Ubuntu 26.04 amd64 guests, kernel `7.0.0-30-generic`, under nested KVM. The
outer test host built the checkout runtime and native frontend; the vendor
package was the pinned MFT `4.34.1-25` above.

The host rebooted with its DPU authority VM stopped and exposed two VFs.
Queries and identity agreed after the DPU returned. Live parameter updates
exercised one VF in trusted-host mode, disabled SR-IOV (zero exposed VFs),
restoration to two VFs, and 32 VFs. Conflicting firmware writes were denied;
firmware reset retained configured settings, factory MAC, and serial. VF1 and
VF32 passed bidirectional ping and 1 MiB TCP integrity checks; removing VF32's
forwarding path left VF1 operational. Restoration to two VFs, jumbo PF traffic,
VF recreation, queue health, and backend/OVS restart recovery passed.

The run required three acceptance-harness corrections: wait for SSH after host
restart, sync guest payloads before forced parameter-update restarts, and
explicitly select `dmfs` before switchdev. The last matches the existing Nico
DPU OS recipe. This guest kernel otherwise selects `hmfs`, whose shared L2 decap
STC request is rejected by the model and surfaces as switchdev ENOSPC. These
results qualify the `dmfs` software-OVS workflow, not that HMFS path or a rebuilt
ARM64 Nico/DOCA image. DPU OS replacement retained its existing skip.

Both workflows exited successfully, and their inner stacks and disposable outer
VM were removed. Evidence was retained on the development host under
`~/.local/state/codex-diagnostics/mlx5-parameters-20261007/`; complete successful
logs are `~/.local/state/codex-tmux/vm-mlx5-local-final.log` and
`~/.local/state/codex-tmux/vm-mlx5-local-mft-final.log`.

## Reproduce the probe

Run in the same disposable catalog as the standalone packet workflow, with the
matching `vm` on PATH. This test owns `mlx5-standalone`; do not run it alongside
the other standalone workflows. It removes the stack on success or failure.

The probe pins NVIDIA MFT Debian packages to version `4.34.1-25`. Checksums
come from NVIDIA's [Arm64 package index](https://linux.mellanox.com/public/repo/doca/baseos8-latest/ubuntu24.04/arm64-sbsa/Packages)
and [AMD64 package index](https://linux.mellanox.com/public/repo/doca/baseos8-latest/ubuntu24.04/x86_64/Packages):

| Guest architecture | SHA-256 |
|---|---|
| Arm64 | `5a42f6e47957c2c80b4c08b0087da2aa088d958d1a72eda1fb29275d979f8afe` |
| AMD64 | `a46ba562edc274fc3f6a6d817bc43edec89d93cbf9a6cb5a6a870fa5a0655627` |
The package remains an external dependency; it is not redistributed here.

```sh
curl -fL -o /tmp/mft_4.34.1-25_arm64.deb \
  https://linux.mellanox.com/public/repo/doca/baseos8-latest/ubuntu24.04/arm64-sbsa/mft_4.34.1-25_arm64.deb
bash devices/mlx5/standalone/mft-test.sh \
  /path/to/mlx5-control /path/to/mlx5-backend \
  /tmp/mft_4.34.1-25_arm64.deb
```

For AMD64 guests, download `mft_4.34.1-25_amd64.deb` from the same repository's
`x86_64` directory and set `MLX5_STACK` to the absolute path of
[vm-amd64.yaml](vm-amd64.yaml). Both packages exercise the same management path.

The guest installer verifies the checksum and architecture, installs the
unaltered vendor package and its userspace dependencies, and checks both tool
versions. It does not replace the guest's stock `mlx5_core` driver. The probe
uses MFT's [direct PCI access](https://docs.nvidia.com/networking/display/mftv421/running%2Bmst%2Bin%2Ban%2Benvironment%2Bwithout%2Ba%2Bkernel),
without installing or loading MST kernel modules.

Both guests exercise their `15b3:a2dc` client PF, discovered from real PCI
sysfs. The `1234:11f2` server is reserved for the DPU backend. The probe runs:

- `mcra BDF 0xf0014.0:16`, expecting BlueField-2 identity `0x214`.
- `mlxreg -d BDF --reg_name MNVGC --get` and `MMHI` for privilege capabilities
  and host identity.
- `mlxprivhost -d BDF query`.
- `mlxconfig -d BDF query INTERNAL_CPU_MODEL NUM_OF_VFS`.

Each command has a deadline. The workflow also requires successful raw
privilege reads, because `mlxprivhost query` can report `PRIVILEGED` when its
underlying `mlxconfig get_raw` fails. It then checks:

- Both clients initially observe `RESTRICTED`.
- Both kernel `vpd` files report the server's serial, unchanged after VM
  restarts and the 16-VF capacity workflow.
- A raw host privilege write and a restricted-host NVConfig write are denied
  by the server, even when the tool's own role check is bypassed.
- DPU `mlxprivhost privilege` becomes visible to both clients.
- The trusted host writes `NUM_OF_VFS=1`; both clients read that stored value
  after a backend restart.
- DPU `mlxprivhost restrict` denies further host writes. Mode and stored
  NVConfig survive complete host and DPU VM stop/start.
- Saved settings leave the active two-VF configuration unchanged until host restart.
- After restart, Linux enumerates exactly one VF of capacity. Saving `SRIOV_EN=0`
  and restarting removes VF capacity while retaining the PF.
- Restoring enabled/two-VF settings and restarting recovers both VFs.
- Setting 16 VFs and restarting binds all 16 to stock `mlx5_core`. VF0 and
  VF15 pass bidirectional ping/TCP and independent forwarding checks before
  another reset restores the two-VF default.
- A service restart restores forwarding without reapplying network setup scripts.
- Software OVS forwards through native PF/VF representors and recovers after service restart.

DPU OS replacement is a separate, currently blocked acceptance check. The CLI
refuses `vm rm` for a stack-owned VM; stack teardown also removes the device.
The default workflow prints `MLX5_DPU_OS_REPLACEMENT_SKIPPED`. Setting
`MLX5_TEST_DPU_REPLACEMENT=1` attempts replacement and currently fails at that
CLI boundary. A successful default run does not prove OS replacement.

OVS installation needs guest package-server access or `MLX5_OVS_DEB_DIR` pointing
to host-side `.deb` files containing OVS and all missing dependencies for the
guest release and architecture. The latter installs with downloads disabled.

Success prints `MLX5_OFFICIAL_MFT_STATE_PASSED`, the packet acceptance markers,
and `MLX5_OFFICIAL_MFT_EXIT=0`. Syscall traces are copied out before teardown
into `build/mlx5-mft-evidence`, or `MLX5_MFT_RESULTS_DIR`. Failures make the
workflow fail; the cleanup trap still removes both VMs.

## Implemented path

Each client PF declares a 24-byte functional PCI vendor capability. The
frontend handles PCI enumeration and immutable capability headers; the Go
model implements the VSC semaphore, address-space selection, CR identity, and
ICMD register-access mailbox. Callbacks queue bounded peer messages and poll
for responses. A missing backend produces a command timeout, never a
successful zero-filled reply.

The server authenticates host/DPU membership outside the guest-controlled
payload. An owned device worker executes both MFT and custom control requests
against the same durable `VMD.FS()` snapshot authority. Storage never blocks frontend
callbacks. Transport backpressure retains completed replies without applying
the mutation again. The OS reads configuration through server BAR0 and handles
packets through BAR1; it cannot replace the firmware authority by writing BAR2.

The configuration register subset is `MGIR`, `MNVGC`, `MMHI`, `MNVQC`,
`MNVDA`, and `MNVIA` (NV configuration reset).
It exposes truthful software identity, one external host and one DPU, privilege
capabilities, and these NVConfig TLVs:

| TLV | Supported behavior |
|---|---|
| Base MAC/GUID, `0x00000002` | Read-only device-owned factory MAC; no GUID support |
| Base MAC/GUID capabilities, `0x00000003` | Read-only 256-address function suffix range |
| Host privilege, `0x07000083` | Shared `PRIVILEGED`/`RESTRICTED` mode; only DPU writes |
| Internal CPU, `0x0000000c` | Stored `INTERNAL_CPU_MODEL` value and factory default; only DPU writes |
| Global PCI, `0x00000080` | Saved `NUM_OF_VFS` and `SRIOV_EN`, activated at host restart; restricted host cannot write |
| Global PCI capabilities, `0x00000081` | Read-only one-PF/32-VF capability; factory configuration has two VFs |

### Flint firmware inventory

`flint -d <PCI-address> q full` uses `MCAM` to discover firmware-control
registers, `MCQS` to enumerate the single active boot component, `MCQI` to
read its capabilities and version, and `MQIS` to read software identity
strings. Offset/length reads are bounded. Unknown components, downstream
devices, information types, and malformed buffers are rejected.

The component identifies itself as `VMCTL_SOFTWARE`. Its numeric firmware
version is the software-model release `1.0.0`, dated `2026-10-03`; it does not
claim a released NVIDIA firmware image. This gives inventory consumers such as
NICo the version and date fields emitted by unmodified Flint. `MGIR`
and the read-only base-MAC NV TLVs obtain the factory MAC from the persisted
logical-device identity. Both clients report that same factory address even
when Linux changes a live interface address.

`MCAM` advertises register availability so unmodified Flint can select this
query path. It does not grant flash-write permission: `MCC` only reports idle,
`MCDA` rejects image data access, all component-register SET requests fail,
and `MCQI` advertises no flash image size, read enable, write capacity, or DMA
transfer support. Firmware burning and flash dumps remain unsupported.

The acceptance workflow compares real Flint output in both guests with the
server's device ID, repeats the query while a live interface MAC is overridden,
restores that interface address, and checks the original factory MAC after guest resets and an NV configuration
reset.
The NICo lab installs the same unmodified MFT release in its DPU-agent image
and uses vendor Flint in the DPU OS. Its factory MAC comes from these device
registers rather than a lab-generated runtime file.

A GET accepts MFT's full 256-byte buffer and returns the actual TLV length.
Unsupported registers, values, and methods fail explicitly. SET unavailable
to a caller returns register status 6 (method not supported). There are no
CLI shims, patched vendor binaries, synthetic sysfs files, or client-side
persistent configuration copies.

## Flint query verification: 2026-10-03

The amd64 standalone workflow passed inside a disposable nested-KVM
`library/vmctl-dev:latest` VM with the PR's checkout-built runtime, Ubuntu
26.04 guests, stock kernel `7.0.0-30-generic`, and unchanged NVIDIA MFT
`4.34.1-25`. `flint -d <PCI-address> q full` succeeded in both host and DPU,
reported `VMCTL_SOFTWARE`, and returned the same device-owned factory MAC
with a 256-address allocation and no GUID support. Live Linux MAC overrides
were applied and restored in both guests without changing Flint's factory
identity. The factory identity also survived complete guest stop/start and
real `mlxconfig reset`, compared against the identity captured before those
operations.

The complete workflow printed `MLX5_OFFICIAL_MFT_EXIT=0`, including existing
privilege restrictions, configuration persistence, 32-VF capacity/forwarding,
PF and VF forwarding, jumbo packets, driver queue health, and OVS recovery.
The Go regression tests fail without component-register support and include
the vendor's 128-byte request in a 124-byte MCQI data area. The full mlx5 Go
suite, control/management race checks, and Staticcheck `v0.8.0-rc.1` passed.
A repeat run with a 1 GiB host guest passed all Flint checks but exhausted
guest memory while enumerating 32 VFs. The amd64 fixture now allocates 2 GiB
to that guest. The complete rerun passed with a 12 GiB outer VM and printed
`MLX5_OFFICIAL_MFT_EXIT=0`; all inner and outer test VMs were removed. This
qualifies the native device query path; NICo provisioning with its separate
wrapper removed was not tested.

## Spark PCI VPD verification: 2026-09-20

On merged-main runtime `063ca7ac`, both clients' real Linux PCI VPD files
matched the server's persisted serial before and after complete guest
stop/start. The standalone workflow also passed PF/two-VF forwarding,
isolation, VF recreation, and driver queue checks.

A second fresh device passed official MFT queries, restricted-host denials,
persisted settings, reset activation, and 16-VF forwarding. Its serial remained
stable across the configuration resets. The remaining duplicate standalone
checks were stopped to proceed with full DPF testing, so this run does not
claim a fresh OVS recovery result. Both test VMs and their device were removed;
all 13 existing Spark lab VM process identities remained unchanged.

## Spark main runtime and 16-VF verification: 2026-09-20

The complete standalone MFT workflow passed directly on Spark after installing
`vm 1.0.0-dev.main.f3248193` and its matching native QEMU 9.2.4. Both guests used
ARM64 KVM, Ubuntu 26.04, stock kernel `7.0.0-30-generic` and `mlx5_core`, and
official MFT `4.34.1-25`.

Official `mlxconfig` saved `NUM_OF_VFS=16` while active capacity remained two.
After host restart, all 16 VFs enumerated and bound to `mlx5_core`. VF0 and VF15
each passed bidirectional ping and 1 MiB TCP integrity checks through separate
DPU Linux bridges. Removing VF15's bridge membership stopped only that path;
VF0 remained reachable, and restoring membership recovered VF15. Saving two
VFs and restarting the host removed the extra DPU TAPs.

The same run then passed the default PF/two-VF forwarding, isolation,
disable/recreation, and driver queue checks. Linux bridge and OVS 3.7.1
forwarding both recovered after a backend service restart. OVS was installed
from an existing ARM64 package bundle with downloads disabled. The workflow
ended with `MLX5_SIXTEEN_VF_CAPACITY_FORWARDING_PASSED`,
`MLX5_OVS_RECONCILE_FORWARDING_PASSED`, and `MLX5_OFFICIAL_MFT_EXIT=0`.

The test VM and logical-device inventories were empty after teardown. All 13
preexisting Spark lab QEMU processes retained their PID and start identity.
Device race tests passed on amd64 and ARM64; the existing DPF example Go race
tests also passed on ARM64. This verifies the standalone device, not a converted
DPF stack. DPU OS replacement remains explicitly skipped at the CLI boundary
described above.

## Merged framework and filesystem verification: 2026-09-20

Rebased onto `main` at `f3248193`, consuming the merged DMA, setup/attachment,
`VMD.FS()`, MSI-X, PCI vendor capability, and SR-IOV APIs. No framework changes
remain in this device branch. Firmware uses durable JSON snapshots through the
filesystem capability, with its worker started by `OnAttach`.

A fresh standalone amd64 stack passed the complete `mft-test.sh` workflow inside
a disposable nested-KVM development VM. It used Ubuntu 26.04, stock kernel
`7.0.0-30-generic` and `mlx5_core`, checkout-built QEMU 9.2.4, and official MFT
`4.34.1-25`. Both client PFs passed official queries; the host PF enumerated at
`0000:09:00.0` with VFs at `.1` and `.2`.

Accepted privilege/NVConfig changes and denied host writes matched the custom
control interface. State survived host and DPU VM restarts. Saving VF settings
left active capacity unchanged until host restart, then Linux observed capacities
of one, zero, and two as requested. Management queries remained operational
while the DPU OS networking service was stopped.

PF and both VFs passed bidirectional ping and 1 MiB TCP integrity, isolation,
disable/recreation, and driver queue health checks. Linux bridge and OVS
forwarding recovered after service restart. The run ended with
`MLX5_OVS_RECONCILE_FORWARDING_PASSED` and `MLX5_OFFICIAL_MFT_EXIT=0`; inner VM
and logical-device inventories were empty after teardown.

Native device race/ABI tests also passed on amd64 and on Spark's ARM64 host.
Filesystem tests cover interrupted initialization, malformed state, and failures
at open, write, file sync, close, rename, and directory sync. A failed durable
write cannot become a successful response or leave the authority serving queries.
Complete DPU OS replacement remains skipped at the public stack ownership guard.

## ABI 2 rebase verification: 2026-09-20

The amd64 workflow passed with nested KVM in a disposable Ubuntu 26.04 test
VM, the ABI 2 frontend built from QEMU 9.2.4, stock `mlx5_core` from kernel
`7.0.0-30-generic`, and unmodified MFT `4.34.1-25`. It used one host and one
DPU with the three attachments in [vm-amd64.yaml](vm-amd64.yaml).

Both clients passed official management queries and device-side permission
checks. Saved VF settings remained inactive until host restart, then Linux
observed capacities of one, zero, and two VFs as configured. PF and both VFs
passed bidirectional ping and 1 MiB TCP integrity checks, isolation, and VF
recreation. Linux bridge forwarding and OVS forwarding recovered after a
backend service restart. The workflow ended with `MLX5_OFFICIAL_MFT_EXIT=0`
and removed both VMs and the logical device.

The PF enumerated at `0000:09:00.0`. This exposed and now guards against the
old probes' assumption that the PF always occupied bus 01. Probes discover it
by vendor/device identity. DPU OS replacement remains explicitly skipped at
the CLI ownership boundary described above.

## Device-owned firmware verification: 2026-09-19

The updated isolated Spark stack passed official MFT queries and device-side
permission checks with MFT `4.34.1-25` and stock kernel `7.0.0-30-generic`.
Stopping the DPU networking service left management queries operational.
Mode and NVConfig persisted through complete host and DPU VM restarts.

Saving one VF preserved the active two-VF configuration until host restart,
which exposed exactly one VF to Linux. Saving `SRIOV_EN=0` and restarting
exposed zero VF capacity while retaining the PF. Restoring enabled/two-VF
settings and restarting exposed two VFs again. The device snapshot reported
zero-trust generation 9 with saved and effective settings both enabled/two VFs.

That run also passed Linux PF/two-VF forwarding, isolation, VF recreation,
ten bidirectional 1 MiB TCP integrity checks, and forwarding after a DPU service
restart. It stopped at offline OVS package installation. After correcting the
installer and re-enabling VFs left disabled by the preceding test, a separate
fresh stack passed OVS 3.7.1 forwarding: PF and both VFs passed bidirectional
ping before and after service restart, and the PF passed 1 MiB TCP integrity
checks initiated from both sides. It printed
`MLX5_OVS_RECONCILE_FORWARDING_PASSED`. The entire combined MFT workflow was not
repeated after those fixture fixes.

Normal, builder and recovery Go suites passed with temporary data on tmpfs.
Device/SDK race tests, both native QEMU builds, vet, Staticcheck, Gosec,
formatting and license checks passed. Final VM, stack and logical-device
inventories were empty; the private test daemon was stopped and Spark's
installed daemon remained unchanged.

The attempted DPU OS replacement stopped at the public CLI's stack-ownership
guard. It was not bypassed. The default workflow now skips this separately
gated check explicitly; a passing default run does not establish OS replacement.
Core tests cover state retention after VM attachment removal, independent
storage for separate logical devices, and deletion on explicit device removal.
Firmware tests cover authority restart, duplicate ownership, missing state,
backpressure and replay of an older reset after a later configuration write.

## Initial MFT verification: 2026-09-19

Before device-owned storage and reset activation were added, the standalone
Arm64 stack on Spark passed the official-tool state checks with
NVIDIA MFT `4.34.1-25`, Ubuntu 26.04, kernel `7.0.0-30-generic`, and the native
QEMU 9.2.4 frontend. Both client PFs retained their stock `mlx5_core` binding.

Official privilege queries and the custom control interface agreed on
`zero-trust` generation 1, `trusted-host` generation 2 after the DPU privilege
command, and `zero-trust` generation 3 after restriction. Raw host privilege
writes and restricted-host NVConfig writes failed at the server. The trusted
host's `NUM_OF_VFS=1` write was visible to both clients after a service restart
and after complete host/DPU VM stop/start. The DPU then restored the stored
value to 2.

PF and two-VF forwarding, bridge isolation, and VF recreation passed ten TCP
integrity checks, each transferring 1,048,576 bytes in each direction with
SHA-256 `fbbab289f7f94b25736c58be46a994c441fd02552cc6022352e3d86d2fab7c83`.
Host-safe normal and recovery suites, targeted race tests, both native QEMU
builds, vet, Staticcheck, Gosec, formatting, and license checks also passed.
The workflow printed the MFT state, PF forwarding, VF forwarding, and driver
health success markers and `MLX5_OFFICIAL_MFT_EXIT=0`. Follow-up VM, stack,
and logical-device inventories were empty after teardown.

## Scope and remaining work

Privilege mode changes take effect immediately in the model. Individual
`mlxprivhost --disable_*` restrictions are not implemented and their raw
writes are rejected. Do not use these flags as an isolation policy: the vendor
CLI may grant privilege before attempting a new restriction. This subset does
not enforce every hardware privilege on the stock driver's command path.

`NUM_OF_VFS` and `SRIOV_EN` have separate saved and effective values. A host
VM restart activates them before PCI enumeration. Ordinary MFT queries report
saved values; the server configuration snapshot reports both. `INTERNAL_CPU_MODEL`
remains stored only. Firmware-reset commands such as `mlxfwreset`, full CPU-mode
topology changes, hardware representors and broader MFT commands remain future work.

Core tests verify that removing a VM attachment preserves the device state
directory. The standalone stack still needs a public operation to replace only
the DPU VM. `vm stack down` removes the logical device and intentionally deletes
its firmware, so it cannot be used for the replacement acceptance check.

The original probe on 2026-09-19 installed MFT successfully but read hardware
identity zero through the legacy PCI config fallback. Adding the functional
VSC removed that blocker. Protocol layouts follow the vendor's
[VSC implementation](https://github.com/Mellanox/mstflint/blob/master/mtcr_ul/mtcr_ul_com.c)
and [ICMD implementation](https://github.com/Mellanox/mstflint/blob/master/mtcr_ul/mtcr_ul_icmd_cif.c),
with live checks against the pinned binary package above.

## Native representor merge qualification (2026-09-23)

The earlier Linux-bridge results above exercised the legacy TAP packet path.
They do not qualify native representor attachment to Linux bridges. A fresh
Spark run with stock kernel 7.0.0-30-generic and unchanged MFT 4.34.1-25 passed
firmware state, privilege, serial persistence, reset, and 16-VF enumeration,
then failed when attaching a native representor to a Linux bridge. The driver
requires eswitch metadata offload that this device does not implement.

The standalone workflows now use software OVS from startup, with hardware
offload disabled. Ping, bidirectional TCP integrity, jumbo frames, isolated
forwarding, and VF recreation remain required. This is a narrower supported
networking profile; it does not turn the failed Linux-bridge run into a pass.
Fresh qualification of this profile passed from a newly created stack with
unchanged MFT 4.34.1-25, stock mlx5_core from kernel 7.0.0-30-generic, and OVS
3.7.1. The complete workflow exited zero, including:

- Firmware privilege/state, saved versus effective configuration, service and
  host/DPU restarts, serial persistence, and capacities 1, 0, 2 and 16.
- Native driver binding on all 16 VFs, VF0/VF15 traffic and selective isolation,
  then restoration to the default capacity.
- PF forwarding and unfragmented MTU 9216 traffic in both directions.
- Two-VF forwarding, selective isolation, removal/recreation, and driver queue
  health while the PF remains usable.
- PF/VF forwarding after backend restart with the same OVS policy.

All 18 TCP checks verified 1,048,576 bytes in each direction with SHA-256
`fbbab289f7f94b25736c58be46a994c441fd02552cc6022352e3d86d2fab7c83`.
The existing DPU-only OS replacement case remained an explicit CLI-limited
skip. No vendor driver or upstream DPF tests were changed. The workflow
removed its two VMs and logical device; the retained DPF lab was untouched.
The separate native SF workflow also passed all 63 driver activations and
both forwarding/recreation cycles, as recorded in [SF.md](SF.md).

The DPU role reports `vmctl modeled BlueField-3 DPU` through MQIS. NICo uses
the `BlueField` description to select DPU inventory from vendor Flint output.
The host role retains its generic mlx5 description; both retain the
`VMCTL_SOFTWARE` product identity.
