---
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
name: cut-vmctl-release
description: Cut a vmctl core release in dsx-ai-factory/vmctl. Use to prepare a changelog from merged pull requests, manage the release changelog pull request, or cut and verify the GitHub release tag.
---

# Cut a vmctl core release

A release starts with an annotated `v<version>` tag on GitHub. The changelog
pull request (PR) must merge before cutting the tag.

Read [AGENTS.md](../../../AGENTS.md) for Git and resource authorization,
[RELEASE.md](../../../RELEASE.md) for the release checklist, and the
[Release workflow](../../../.github/workflows/release.yml) for tag handling.

## Prepare and merge the changelog

1. Identify the requested version, the previous release tag on the target
   branch, and a proposed release commit on that branch. Default to `main`.
   Check GitHub for the requested tag before preparing the release. Report
   an existing tag that points to a different commit.
2. Review the PRs merged into the target branch in the range
   `<previous-tag>..<proposed-commit>`. Use the commits in the range and their
   associated GitHub pull requests so squash and rebase merges are included.
   For the first release, review the merged PRs through the proposed commit.
   Read PR descriptions and relevant diffs to summarize user-visible changes,
   including upgrade instructions, deprecations, security fixes, and known
   limitations. Account for any direct commits that affect users.
   For an initial release, prioritize setup, migration, and API status. Link
   to the reference docs for individual features.
3. Update [CHANGELOG.md](../../../CHANGELOG.md) for the requested version.
   Open the next Unreleased section above the version entry for both
   prereleases and final releases. Date the entry for a final release.
4. Match the checkout development marker to the release's base version.
   For example, `v0.1.0-alpha.1` uses `0.1.0-dev` for checkout builds.
   Update `developmentVersion` in [buildinfo](../../../internal/buildinfo/info.go),
   its [test](../../../internal/buildinfo/info_test.go), and any documentation
   that quotes the previous marker. Release builds still report the exact
   version from the tag without the leading `v`.
5. Include the changelog and any marker updates in the release PR.
   Record the previous tag and reviewed commit in the changelog PR body so
   reviewers can verify the range. With authorization, open the PR and wait
   for it to merge.

## Cut the tag on GitHub

1. Use the changelog PR's resulting commit on the target branch as the tag
   target. Reconcile the final range through that commit with the changelog.
   If other changes landed before the PR merged and the entry needs updating,
   merge a follow-up changelog PR and use its resulting commit. Later merges
   are outside the range for a tag at that commit.
2. Qualify the exact target using the local checks, required GitHub
   checks, and clean-host archive smoke test in the release checklist. Follow
   the archive commands in RELEASE.md using the version without its leading
   `v`, the target revision, and that commit's build time and source epoch.
3. When the target is the head of `main`, use the manual **Release** workflow
   with the exact `new_tag`. Obtain explicit authorization to dispatch it and
   publish that version. The workflow tests and builds the selected commit
   before creating the annotated tag and publishing the release.
   For an approved target other than the head of `main`, create an annotated
   tag at the exact commit, confirm its target, and follow the repository's
   signature and push authorization rules. Pushing the tag starts the same
   Release workflow.
   The GitHub release links to the tagged changelog. A tag with a prerelease
   suffix such as `v0.1.0-rc.1` produces a GitHub prerelease.
4. Monitor the workflow and verify the published release, checksums,
   provenance, and binary metadata against the tagged revision. If
   publication fails, report the failure and preserve the tag
   for diagnosis. Tag replacement, workflow reruns, and manual publication
   require their own authorization.
