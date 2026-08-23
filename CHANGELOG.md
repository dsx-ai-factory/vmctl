# Changelog

All notable core product changes are recorded here. This project follows
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

Examples, including the NICo lab, demonstrate ways to build on `vm`; they are
not part of the core compatibility promise.

## [1.0.0] - Unreleased

### Added

- Local-first VM, image, network, stack, runtime-daemon, readiness, and health
  workflows for direct QEMU hosts.
- Rootless flat L2 networks, explicit host exports, port publication, dynamic
  NIC attachment, and offline WireGuard/VXLAN pairing.
- Versioned `.vmi` image artifacts with OCI registry transfer.
- Strict stack format 0.1 and deterministic text/JSON build provenance.
- Executable-owned Debian/Ubuntu host dependency installation with a scoped
  HashiCorp APT repository for required Packer.
- Host-safe unit, recovery, race, vet, and build gates plus supplemental nested
  L1 acceptance.

### Known limitations

- Automatic host dependency installation supports Debian and Ubuntu on amd64.
- State upgrades are automatic and forward-only; 1.0 has no built-in backup or
  restore command.
- Runtime supervision across every user-manager teardown and host reboot is
  post-1.0 work.
- Crash-safe replay of multi-effect BMC power requests is post-1.0 work.
