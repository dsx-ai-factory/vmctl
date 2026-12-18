<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: MIT
-->

# Changelog

All notable core product changes are recorded here. This project follows
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

Examples demonstrate ways to build on `vm`. The
[compatibility policy](docs/compatibility.md) defines the planned Version 1
support contract.

## [Unreleased]

### Added

- Stack checkpoint restore checks the captured CPU model for KVM guests
  using host passthrough, including KVM selected by `auto`. A mismatch
  stops restore before registration and reports both CPUs. Older checkpoints
  without CPU metadata remain readable.

- `vm vmm list`, `install`, `build` and `use` manage QEMU builds without
  changing the host default. Users can install a checksummed archive from
  their own mirror and select it per state directory. `vm describe` shows
  the running VM's QEMU version and build ID.
- Native-device VMs can use a QEMU build pinned in `.vm.cfg` or the stack.
  Stack formats 0.5–0.7 honor `vmm.build_id` on new starts. Format 1.0
  validates and preserves it in normalized output. [Migration 76](docs/state-migrations.md)
  stores the stack pin separately from each running VM's build and preserves
  IPMI settings. Older binaries refuse the upgraded database.
  Upgrade the client and daemon together for request configuration version 8,
  then restart the daemon. After editing `.vm.cfg`, run `vm ps` for each
  affected state directory to refresh settings for BMC and recovery starts.
- QEMU build IDs now identify the same recipe across host architectures.
  This changes the default ID on **every host**, even when the recipe is
  unchanged. The next `sudo vm host setup --apply --native-devices` rebuilds
  the default runtime from source if the new build is missing. If you publish
  prebuilt runtimes, [publish a new archive and checksum](docs/vmm-packaging.md)
  for each platform under the new ID. Keep older builds for existing pins
  and checkpoints.
  [#392](https://github.com/dsx-ai-factory/vmctl/pull/392)

- `vm device inspect` reports `storage_directory`, the absolute host path of a
  device's storage, for devices that declare a filesystem. Other devices omit
  the field. The stack's owner can create and remove the control files a device
  documents there without knowing the state directory layout. See
  [host location and control files](docs/device-filesystem.md#host-location-and-control-files).
  [#396](https://github.com/dsx-ai-factory/vmctl/pull/396)

## [0.1.0] - 2026-12-16

This is the first regular release of vmctl. For a new installation, follow
[host setup](docs/user/installation.md). The changes below cover upgrades
from [0.1.0-alpha.2](#010-alpha2).

### Added

- Set `ipmi: {}` on a stack machine to enable [in-band IPMI](docs/yaml-stacks.md#in-band-ipmi)
  through QEMU's simulated BMC over PCI KCS. Linux guests need `ipmi_si` and
  `ipmi_devintf` to expose `/dev/ipmi0`.
  Migration 75 persists the setting. Changing it restarts the VM, and simulated
  BMC state resets on restart. Adding AArch64 IPMI support changes the managed
  QEMU build ID. [#391](https://github.com/dsx-ai-factory/vmctl/pull/391)

### Changed

- Core library image builds now default to the `host` CPU model. Accelerator
  defaults are unchanged. Set `qemu_cpu_model` and `qemu_accelerator` through
  `image.build.args` or `vm image build --arg`. For [ARM64 emulation](library/README.md),
  pass `--arg qemu_accelerator=tcg --arg qemu_cpu_model=cortex-a72` on each build.
  [#393](https://github.com/dsx-ai-factory/vmctl/pull/393)

### Fixed

- Run `sudo vm host setup --apply` again to install host-wide udev rules
  that preserve access to `/dev/kvm` during VM creation and teardown.
  Device permissions and group membership stay unchanged. On systemd 255,
  hosts with extra udev tags on `/dev/kvm` may still encounter an access
  race after a rules reload. See [KVM access during VM startup](docs/host-setup.md#keep-kvm-access-during-vm-startup).
  [#394](https://github.com/dsx-ai-factory/vmctl/pull/394)

## [0.1.0-alpha.2]

The alpha.1 workflow stopped before publishing archives. The release workflow
now validates the release before creating the tag. See the
[initial alpha notes](#010-alpha1) for setup and migration guidance.
[#376](https://github.com/dsx-ai-factory/vmctl/pull/376)

### Added

- Native Arm devices can expose ACPI MMIO companions, handle SMCCC calls, and
  select platform-bus placement. PCI devices can specify a minimum VF MSI-X
  aperture size.
  [#379](https://github.com/dsx-ai-factory/vmctl/pull/379), [#381](https://github.com/dsx-ai-factory/vmctl/pull/381), [#373](https://github.com/dsx-ai-factory/vmctl/pull/373)

- BMC virtual media limits in `.vm.cfg`: `virtual-media.max-upload-mib`
  (default 4096, at most 8192) and `timeouts.virtual-media-import` (default
  30s, at most 30m) let a library BMC insert an installer image larger than
  4 GiB, such as the BlueField-4 OS image. The VMD media protocol gains a
  `describe` operation that reports both limits; `vm-bmc-virsh` sizes uploads
  and its import budget from it (`vm-bmc-virsh media-limits` prints it), and
  falls back to 4 GiB and 30 seconds with a daemon that predates it. Request
  configuration version 7 carries the new settings. Native-device media,
  retained-media quotas and BMC firmware staging do not change.
  [Virtual media](docs/virtual-media.md#upload-limits)
  [#377](https://github.com/dsx-ai-factory/vmctl/pull/377)
- `vm-bmc-virsh board-full-power-cycle` and `board-prepare-host-reset` drive
  the vmctl-library board power controller from a BMC guest, so a library BMC
  can power cycle every machine of its board. The commands use the device's
  register, not the daemon's BMC protocol, and fail when the guest has no such
  device. [BMC guest shims](library/bmc/shims/README.md#board-power-commands)
  [#383](https://github.com/dsx-ai-factory/vmctl/pull/383)

- Each machine has a power generation: a persistent count that changes
  whenever the machine's power changes, whether through a `vm` command, a BMC
  guest, a native device, recovery, or the guest powering itself off. A caller
  that remembers the result of a power operation can tell whether anything has
  changed the machine's power since. It appears in `vm inspect` as
  `power_generation`, in a native device's `ChipState.PowerGeneration`, and to
  a BMC guest through the new `power_generation` request, which
  `vm-bmc-virsh power-generation` and `board-full-power-cycle
  --power-generation` print. State schema 74 adds the count; older `vm`
  versions refuse the migrated database. No power operation changes behavior.
  [Power generation](docs/operations.md#power-generation)
  [#387](https://github.com/dsx-ai-factory/vmctl/pull/387)

### Changed

- Device SDK power controls check the caller and target grants. A device
  request joins a matching active management operation or waits for a
  conflicting operation to finish before applying its own action.
  [#382](https://github.com/dsx-ai-factory/vmctl/pull/382), [#389](https://github.com/dsx-ai-factory/vmctl/pull/389)
- Protected checkpoint restore can reuse verified machine files.
  [#380](https://github.com/dsx-ai-factory/vmctl/pull/380)

- The library bmc-mock import watchdog follows the reported import budget plus
  10 seconds, so with default settings it now fires after 40 seconds instead
  of 30.
  [#377](https://github.com/dsx-ai-factory/vmctl/pull/377)

### Fixed

- Native I²C devices queue replies to overlapping requests. The AST2600 SPI
  controller preserves DMA grants across transfers.
  [#388](https://github.com/dsx-ai-factory/vmctl/pull/388), [#384](https://github.com/dsx-ai-factory/vmctl/pull/384)

- If a device power-off fails while stopping the runtime, the stop request
  remains pending. A repeated device power-off returns a conflict until
  recovery completes the original stop.
  [#382](https://github.com/dsx-ai-factory/vmctl/pull/382)

- On the first reconciliation after upgrade, a stopped VM whose saved target is
  running boots again. This includes VMs left stopped by an earlier guest
  shutdown. Use a managed stop to persist a stopped target.
  [#390](https://github.com/dsx-ai-factory/vmctl/pull/390)

- A guest reset returns the native AST2600 I²C controller's global control and
  clock divider registers to their defaults. Before, a guest that selected the
  new register layout left it selected across a reboot, and boot firmware that
  drives the legacy layout could not use the bus: the BlueField-3 BMC boot
  loader could not read its MAC address from the board EEPROM after a warm
  reboot. The source preparation changes the runtime build ID. Hosts rebuild
  native QEMU on their next `vm host setup --apply --native-devices`.
  [#386](https://github.com/dsx-ai-factory/vmctl/pull/386)

## [0.1.0-alpha.1]

First vmctl core alpha for evaluation. See the [user guides](docs/user/index.md)
for feature details and examples, and the [device SDK reference](docs/device-interfaces.md)
for native devices.

### Before running the alpha

- **Start with fresh state.** Upgrades from development state are unsupported.
  This alpha adds forward-only SQLite migrations for machine reconciliation and
  power requests. Back up the full state directory before opening an existing
  database. The automatic SQLite rollback point covers the database. A full
  backup also preserves images, disks, and keys. [State migrations](docs/state-migrations.md)
- **Refresh managed QEMU.** Rerun `sudo vm host setup --apply --native-devices`
  to rebuild a source-installed runtime. The AST2600 IPMB receive fix changes
  the QEMU build ID. If you use a prebuilt runtime, select one built from this
  release. Then run `vm setup` and `vm doctor`. [Host setup](docs/host-setup.md#native-pci-device-runtime)
- **Keep runtimes needed for checkpoint restore.** Restore uses the captured
  QEMU version and build ID. Legacy checkpoints without a build ID can use a
  unique installed build matching their version. Eligible device-less bundles
  can try the active runtime with `--allow-legacy-qemu-version`. Checkpoints with
  embedded device libraries require recapture. [Checkpoint restore](docs/stack-checkpoints.md)
- **Check host support.** Linux amd64 and arm64 archives are available. Automatic
  setup supports Debian and Ubuntu on both architectures. The supported runtime
  tier is Debian or Ubuntu on amd64 with a systemd user manager. Arm64 runtime
  support is best effort.
  [Host support](docs/compatibility.md#host-support)

### API and format status

- The CLI, structured output, Stack YAML, device SDK, and persisted formats may
  change during the alpha. Run `vm version --format json` to record the binary
  revision and supported formats. [Planned 1.x compatibility policy](docs/compatibility.md)
- Use stack formats 0.1 through 0.7 for deployment. Stack format 1.0 is a preview
  available through `vm stack validate` and `vm stack config`. [Stack formats](docs/stack-file-specification.md)
- If you have development scripts, use `vm ps -a` for `vm list` or `vm ls`,
  `vm rm` for `vm destroy`, `vm pause` and `vm unpause` for `vm freeze` and
  `vm unfreeze`, and `vm image rm` for `vm image delete`.
- Review scripts that read machine state. `vm wait` can wait for a committed
  observation or a specific power operation. `vm inspect --no-wait` reads
  the last committed snapshot immediately. [Daemon reconciliation](docs/runtime-daemon.md)

### Security

Security fixes for the alpha land on `main`. Report vulnerabilities through
NVIDIA Product Security. [Security policy](SECURITY.md)
