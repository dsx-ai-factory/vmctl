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

- Optional BMC virtual media import policy: `VM_VIRTUAL_MEDIA_POLICY` names a
  `vmctl-virtual-media/v1` JSON file that raises the per-upload limit up to
  8 GiB and the import timeout up to 30 minutes, so a library BMC (bmc-mock)
  can insert an installer image larger than 4 GiB, such as the BlueField-4 OS
  image. The vm daemon, `vm-bmc-virsh` and the library bmc-mock validate it at
  startup, `vm-bmc-virsh --media-policy` reports it, and
  `library/bmc/run-bmc-mock.sh` mounts it read-only into the bmc-mock
  container. Without the file, the 4 GiB limit and 30-second import budget
  stay; native-device media limits, retained-media quotas and BMC firmware
  staging do not change.
  [Virtual media](docs/virtual-media.md#import-policy)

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
