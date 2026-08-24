<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Changelog

All notable core product changes are recorded here. This project follows
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

Examples, including the NICo lab, demonstrate ways to build on `vm`; they are
not part of the core compatibility promise.

## [1.0.0] - Unreleased

### Added

- Local-first lab infrastructure for composing VM, image, network, stack,
  runtime-daemon, readiness, and health workflows on direct QEMU hosts.
- Rootless flat L2 networks, explicit host exports, port publication, dynamic
  NIC attachment, and guest-transparent two-host WireGuard/VXLAN pairing for
  architecture-native lab placement.
- Versioned `.vmi` image artifacts with OCI registry transfer.
- Strict stack formats 0.1 and 0.2, including VM-owned image builds, optional
  inferred tags, typed build arguments, and explicit build-before-up behavior.
- Recipe-owned QCOW parents, direct image build arguments, and reusable Ubuntu,
  DHCP, NAT, and PXE image recipes.
- Apache-2.0 licensing with NVIDIA copyright notices and enforced SPDX headers
  across first-party source and documentation.
- Executable-owned Debian/Ubuntu host dependency installation with a scoped
  HashiCorp APT repository for required Packer.
- Host-safe unit, recovery, race, vet, and build gates plus supplemental nested
  L1 product and reusable-library acceptance suites.

### Known limitations

- Automatic host dependency installation supports Debian and Ubuntu on amd64.
- State upgrades are automatic and forward-only; 1.0 has no built-in backup or
  restore command.
- Runtime supervision across every user-manager teardown and host reboot is
  post-1.0 work.
- Crash-safe replay of multi-effect BMC power requests is post-1.0 work.
