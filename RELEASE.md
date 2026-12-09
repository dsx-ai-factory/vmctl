<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: MIT
-->

# Release process

Only the exact tagged revision is eligible for release. Core release gates are
formatting, host-safe unit, recovery, race, gosec, vet, Staticcheck, and build
checks, including the host-safe example contracts run by `just check-ci`.
VM example acceptance remains supplemental; it is separate from those required
host-safe checks.

The release describes `vm` as local-first lab infrastructure. It must preserve
the documented host-local ownership model and two-host network-pairing
contract without claiming a distributed scheduler, VM migration, or shared lab
state.

## Before tagging

- Review the pull requests merged since the previous release tag and put the
  user-visible changes, migrations, deprecations, security changes, and known
  limitations in `CHANGELOG.md`. For a first release, review the history
  through the proposed revision. Open an `Unreleased` section above the new
  version entry for both prereleases and final releases. Date the entry for a
  final release. Merge the changelog PR and confirm the resulting commit is
  covered by the review before tagging it.
- Confirm the [compatibility policy](docs/compatibility.md), supported host
  table, [security policy](SECURITY.md), README release status, and installation
  documentation are current.
- Run `just install-check-tools` once, then `just check-ci` and
  `just test-race` on the intended revision. This includes the MIT
  source-header check and the race-detector suite.
- Confirm every required GitHub check is green for that exact revision.
- Build the candidate archives and exercise installation, `vm version`,
  full dependency setup, `vm doctor`, daemon setup, image import, and a basic
  lifecycle in a clean supported Debian/Ubuntu amd64 environment. It may be a
  physical host or a VM that owns its kernel and systemd user manager and
  exposes the real AppArmor, KVM, vhost-vsock, namespace, and networking
  boundaries under test.
  The checked-in L1 compatibility matrix verifies ordinary source-revision
  dependency setup, repeated `vm setup` and `vm doctor`, daemon activation, and
  `vm network list`, but it does not replace this archive-installation and
  lifecycle qualification. Retain both forms of evidence for the exact
  candidate revision.
- Confirm the worktree contains no uncommitted release changes.
- Confirm the repository has immutable releases enabled and the security
  reporting route in `SECURITY.md` is available for the repository's current
  visibility. Enable private vulnerability reporting when GitHub offers it for
  that visibility.

## Reproduce artifacts locally

The builder accepts all source identity as explicit input and never derives it
from a mutable checkout:

```sh
version=0.1.0-alpha.1
revision=$(git rev-parse HEAD)
source_epoch=$(git show -s --format=%ct "$revision")
build_time=$(date -u -d "@$source_epoch" +%Y-%m-%dT%H:%M:%SZ)
just release-build "$version" "$revision" "$build_time" "$source_epoch"
just release-check "$version" "$revision"
```

The output is two deterministic Linux archives and `SHA256SUMS` in `dist/`.
Each archive contains only `vm`, `LICENSE`, and the
[archive installation README](packaging/release/README.md). Building the same
revision, version, timestamp, Go toolchain, and dependency graph produces the
same bytes.

## Publish

In GitHub Actions, select **Release**, choose **Run workflow** on `main`, and
enter an unused `new_tag` such as `v0.1.0-alpha.2`. Confirm that the head of
`main` is the reviewed release commit and has the corresponding changelog
entry. The workflow runs the core and race checks on that commit, builds and
verifies the Linux amd64 and arm64 archives, and signs a provenance
attestation from `SHA256SUMS`. It then creates the annotated tag at the tested
commit and publishes the assets in the same run. A failure before tag
creation leaves the tag name available.

Pushing an existing local annotated `v<version>` tag also starts the Release
workflow on the tagged commit. Both paths link the release page to the
changelog at the tag. Provenance records the commit and the workflow's
triggering ref, which is `main` for a manual release.

Verify a downloaded archive with both mechanisms:

```sh
sha256sum --check SHA256SUMS
version=0.1.0-alpha.1
gh attestation verify "vm-${version}-linux-amd64.tar.gz" -R dsx-ai-factory/vmctl
```

## After publishing

- In a clean supported Debian/Ubuntu amd64 environment, confirm
  `vm version --format json`, `vm doctor`, daemon setup, image import, and a
  basic machine lifecycle. A physical host and a capability-faithful VM are
  equivalent for this check. Smoke-test the arm64 binary on a clean arm64
  environment when available. That manual/best-effort host tier is
  supplemental.
- Confirm the GitHub release, tag, changelog, archive names, checksum, binary
  metadata, and attestation all identify the same version and revision.
- Confirm the tagged changelog has an open `Unreleased` section for subsequent
  development. For a final release, confirm the version entry carries the
  release date.
- Retain the required workflow results and release attestation. Manual L0
  functional and main-push L1 compatibility manifests remain useful supplemental
  evidence, not a release requirement.
