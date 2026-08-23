# Releases and compatibility policy

Status: in progress

Priority: HIGH

## Motivation

The repository source now reports `1.0.0`, but it does not yet have release
artifacts, an explicit license file, or a defined compatibility lifetime for
persisted state, stack files, image artifacts, and network-pair protocols.
Those remaining release-engineering contracts must be completed before a
public GitHub release is represented as reproducible and supported.

## Scope

- Select and add an explicit project license.
- Derive semantic version and source-revision information at build time.
- Publish checksummed, signed Linux binaries and reproducible release notes.
- Define compatibility promises for SQLite state, stack YAML, `.vm.cfg`, `.vmi`
  artifacts and network-pair tokens.
- Publish a supported host matrix covering distributions, kernels, QEMU,
  Packer, architectures, KVM, AF_VSOCK, AppArmor, and network tooling.
- Define deprecation, migration, rollback, and security-fix policies.
- Add a changelog and a repeatable release checklist.

## Non-goals

- Promising compatibility for undocumented internal packages or SQLite tables.
- Supporting every Linux distribution or QEMU version.
- Building a hosted update service or package repository in the first release.
- Guaranteeing downgrade after a state migration without a verified backup.

## Proposed CLI and data model

`vm version` should report a stable semantic version. An explicit structured
form supports automation:

```sh
vm version
vm version --format json
```

Build metadata should include `Version`, `Revision`, `BuildTime`, and `Dirty`.
Structured output also reports supported persisted and wire-format versions.
No release metadata belongs in the mutable state database.

## Implementation phases

1. Resolve the license and document the initial compatibility surface.
2. Inject deterministic build metadata and add exact version-output tests.
3. Define the supported host and dependency matrix.
4. Add release archives, checksums, signatures, changelog, and checklist.
5. Cut a prerelease and exercise installation, upgrade, and rollback guidance
   on clean supported hosts.

## Verification strategy

- Exact text and JSON version-output tests for development and release builds.
- Archive-content, checksum, signature, executable-mode, and architecture tests.
- Upgrade fixtures from every supported released state schema.
- Clean-host installation and accepted-flow runs for the supported matrix.
- Documentation review proving each public format has an owner and policy.

## Acceptance criteria

- The repository has an explicit license and versioned release artifacts.
- `vm version` identifies the binary and its supported persisted formats.
- Users can determine whether a host and existing state are supported before
  mutation.
- Release notes identify migrations, deprecations, known limitations, and
  verification completed.
- A documented process can reproduce the release without editing source files.

## Risks

- An overly broad compatibility promise can freeze immature interfaces.
- Signing-key custody can become a release bottleneck or security liability.
- Host matrices can imply confidence that acceptance coverage does not justify.
- Semantic versioning does not by itself prevent behavioral incompatibility.

## Unresolved decisions

- Which license matches the intended contributor and distribution model.
- Which public surfaces become stable in the first prerelease.
- Whether binaries are signed directly, through provenance attestations, or
  both.
- Which distributions and QEMU versions receive full versus best-effort support.
- Whether packaging beyond release archives belongs in this repository.
