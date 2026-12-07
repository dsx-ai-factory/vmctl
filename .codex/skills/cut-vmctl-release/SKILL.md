---
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
name: cut-vmctl-release
description: Cut a vmctl core release in nvidia-dev/vmctl. Use to prepare a changelog from merged pull requests, manage the release changelog pull request, or cut and verify the GitHub release tag.
---

# Cut a vmctl core release

A release is an annotated `v<version>` tag pushed to GitHub. The changelog
merge request (a GitHub pull request) must merge before cutting the tag.

Read [AGENTS.md](../../../AGENTS.md) for Git and resource authorization,
[RELEASE.md](../../../RELEASE.md) for the release checklist, and the
[Release workflow](../../../.github/workflows/release.yml) for tag handling.

## Prepare and merge the changelog

1. Identify the requested version, the previous release tag on the target
   branch, and a proposed release commit on that branch. Default to `main`.
   Check GitHub for the requested tag before preparing the release. Report
   an existing tag that points to a different commit.
2. Review the MRs merged into the target branch in the range
   `<previous-tag>..<proposed-commit>`. Use the commits in the range and their
   associated GitHub pull requests so squash and rebase merges are included.
   For the first release, review the merged MRs through the proposed commit.
   Read MR descriptions and relevant diffs to summarize user-visible changes,
   including upgrade instructions, deprecations, security fixes, and known
   limitations. Account for any direct commits that affect users.
3. Update [CHANGELOG.md](../../../CHANGELOG.md) for the requested version.
   Date the entry for a final release and open the next Unreleased section.
   Record the previous tag and reviewed commit in the changelog MR body so
   reviewers can verify the range. With authorization, open the MR and wait
   for it to merge.

## Cut the tag on GitHub

1. Use the changelog MR's resulting commit on the target branch as the tag
   target. Reconcile the final range through that commit with the changelog.
   If other changes landed before the MR merged and the entry needs updating,
   merge a follow-up changelog MR and use its resulting commit. Later merges
   are outside the range for a tag at that commit.
2. Qualify the exact target using the local checks, required GitHub
   checks, and clean-host archive smoke test in the release checklist. Pass
   the requested version without its leading `v` to `just release-build` and
   `just release-check`. Derive the build timestamp from the target commit.
3. After the checks pass, create the annotated `v<version>` tag at that
   commit with authorization. Confirm its target and apply the repository's
   outgoing signature verification rules. With explicit authorization,
   push the specific tag to `nvidia-dev/vmctl`. The tag workflow validates,
   builds, attests, and publishes the Linux amd64 and arm64 archives
   and `SHA256SUMS` with generated GitHub release notes. A tag with a
   prerelease suffix such as `v0.1.0-rc.1` produces a GitHub prerelease.
4. Monitor the workflow and verify the published release, checksums,
   provenance, and binary metadata against the tagged
   revision. If publication fails, report the failure and preserve the tag
   for diagnosis. Tag replacement, workflow reruns, and manual publication
   require their own authorization.
