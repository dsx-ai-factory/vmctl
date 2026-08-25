#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly REPOSITORY_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
work_dir=$(mktemp -d "${TMPDIR:-/tmp}/vm-release-publish-check.XXXXXX")
cleanup() {
  local status=$?
  trap - EXIT
  rm -rf -- "$work_dir"
  exit "$status"
}
trap cleanup EXIT

install -d -m 0700 "$work_dir/bin" "$work_dir/dist"
touch "$work_dir/dist/SHA256SUMS"
touch "$work_dir/dist/vm-1.0.0-rc.1-linux-amd64.tar.gz"
touch "$work_dir/dist/vm-1.0.0-rc.1-linux-arm64.tar.gz"
touch "$work_dir/dist/vm-1.0.0-linux-amd64.tar.gz"
touch "$work_dir/dist/vm-1.0.0-linux-arm64.tar.gz"
touch "$work_dir/dist/vm-1.0.0+build-1-linux-amd64.tar.gz"
touch "$work_dir/dist/vm-1.0.0+build-1-linux-arm64.tar.gz"

cat >"$work_dir/bin/gh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
: "${GH_CAPTURE:?}"
printf '%s\n' "$@" >"$GH_CAPTURE"
EOF
chmod 0700 "$work_dir/bin/gh"

GH_CAPTURE="$work_dir/prerelease.args" \
GITHUB_REF_NAME=v1.0.0-rc.1 \
VM_RELEASE_VERSION=1.0.0-rc.1 \
OUTPUT_DIR="$work_dir/dist" \
PATH="$work_dir/bin:$PATH" \
  "$REPOSITORY_DIR/scripts/publish-release.sh"
grep -Fx -- '--prerelease' "$work_dir/prerelease.args" >/dev/null
grep -Fx -- '--latest=false' "$work_dir/prerelease.args" >/dev/null

GH_CAPTURE="$work_dir/final.args" \
GITHUB_REF_NAME=v1.0.0 \
VM_RELEASE_VERSION=1.0.0 \
OUTPUT_DIR="$work_dir/dist" \
PATH="$work_dir/bin:$PATH" \
  "$REPOSITORY_DIR/scripts/publish-release.sh"
if grep -Fx -- '--prerelease' "$work_dir/final.args" >/dev/null; then
  printf 'Final release was incorrectly marked as a prerelease.\n' >&2
  exit 1
fi
if grep -Fx -- '--latest=false' "$work_dir/final.args" >/dev/null; then
  printf 'Final release was incorrectly excluded from latest-release selection.\n' >&2
  exit 1
fi

GH_CAPTURE="$work_dir/build-metadata.args" \
GITHUB_REF_NAME=v1.0.0+build-1 \
VM_RELEASE_VERSION=1.0.0+build-1 \
OUTPUT_DIR="$work_dir/dist" \
PATH="$work_dir/bin:$PATH" \
  "$REPOSITORY_DIR/scripts/publish-release.sh"
if grep -Fx -- '--prerelease' "$work_dir/build-metadata.args" >/dev/null; then
  printf 'Build metadata was incorrectly classified as a prerelease.\n' >&2
  exit 1
fi

printf 'Release publication arguments are correct.\n'
