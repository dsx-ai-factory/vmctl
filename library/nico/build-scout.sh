#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -eq 3 ]] || {
  printf 'usage: %s NICO_VERSION OUTPUT REVISION_OUTPUT\n' "$0" >&2
  exit 2
}

readonly REQUESTED_VERSION=$1
readonly OUTPUT=$2
readonly REVISION_OUTPUT=$3
readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"

case "$REQUESTED_VERSION" in
  [A-Za-z0-9]*) ;;
  *) printf 'NICo version must be a tag name or full lowercase commit SHA\n' >&2; exit 2 ;;
esac
case "$REQUESTED_VERSION" in
  *[!A-Za-z0-9._-]*|*..*|*.lock|*.)
    printf 'NICo version must be a tag name or full lowercase commit SHA\n' >&2
    exit 2
    ;;
esac
[[ ${#REQUESTED_VERSION} -le 128 ]] || {
  printf 'NICo version must be a tag name or full lowercase commit SHA\n' >&2
  exit 2
}

for command in curl docker git jq strings sha256sum flock; do
  command -v "$command" >/dev/null 2>&1 || {
    printf 'NICo Scout build requires command: %s\n' "$command" >&2
    exit 1
  }
done

if [[ $REQUESTED_VERSION =~ ^[0-9a-f]{40}$ ]]; then
  revision=$REQUESTED_VERSION
else
  revision=$(
    curl --fail --silent --show-error --location \
      --header 'Accept: application/vnd.github+json' \
      --header 'X-GitHub-Api-Version: 2022-11-28' \
      "https://api.github.com/repos/NVIDIA/infra-controller/commits/$REQUESTED_VERSION" |
      jq -er '.sha | select(type == "string" and test("^[0-9a-f]{40}$"))'
  )
fi

# Cache outside image build contexts: only the binary and revision are inputs.
# Resolve the builder tag to its immutable ID so toolchain changes invalidate it.
builder_image=${NICO_ARM64_BUILDER_IMAGE:-build-artifacts-container-cross-aarch64:latest}
cache_root=${XDG_CACHE_HOME:-$HOME/.cache}/vmctl/nico-scout
install -d -m 0755 "$cache_root"
cache_key() {
  local builder_id
  builder_id=$(docker image inspect --format '{{.Id}}' "$builder_image") || return
  {
    printf '%s\n' "$revision" "$builder_image" "$builder_id"
    sha256sum "$SCRIPT_DIR/build-scout.sh" "$SCRIPT_DIR/images/build/build-arm64-nico.sh" | cut -d ' ' -f 1
  } | sha256sum | cut -d ' ' -f 1
}
# Serialize producers, including the first build that creates the builder image.
exec 9>"$cache_root/lock"
flock 9
if key=$(cache_key 2>/dev/null); then
  cached=$cache_root/$key
  if [[ -x $cached/forge-scout && -f $cached/sha256 ]] &&
      (cd "$cached" && sha256sum --check --status sha256); then
    install -D -m 0755 "$cached/forge-scout" "$OUTPUT"
    install -D -m 0600 /dev/null "$REVISION_OUTPUT"
    printf '%s\n' "$revision" >"$REVISION_OUTPUT"
    printf 'Scout cache hit: %s\n' "$revision"
    exit 0
  fi
fi

work_dir=$(mktemp -d "${TMPDIR:-/tmp}/nico-scout-build.XXXXXX")
cleanup() {
  rm -rf -- "$work_dir"
}
trap cleanup EXIT HUP INT TERM

source_dir=$work_dir/infra-controller
git init "$source_dir" >/dev/null
git -C "$source_dir" remote add origin https://github.com/NVIDIA/infra-controller.git
git -C "$source_dir" fetch --depth 1 --no-tags origin "$revision"
source_revision=$revision
git -C "$source_dir" checkout --detach "$source_revision"
git -C "$source_dir" -c protocol.version=2 submodule update \
  --init --recursive --depth 1

NICO_BUILD_VERSION=v0.0.0-vm \
  "$SCRIPT_DIR/images/build/build-arm64-nico.sh" "$source_dir"
scout=$source_dir/target-arm64-local/aarch64-unknown-linux-gnu/release/forge-scout
[[ -x $scout ]] || {
  printf 'NICo Scout build did not produce forge-scout\n' >&2
  exit 1
}
key=$(cache_key)
cached=$cache_root/$key
install -d -m 0755 "$cached"
install -m 0755 -- "$scout" "$cached/forge-scout"
(cd "$cached" && sha256sum forge-scout >sha256)
install -D -m 0755 -- "$scout" "$OUTPUT"
install -D -m 0600 /dev/null "$REVISION_OUTPUT"
printf '%s\n' "$source_revision" >"$REVISION_OUTPUT"

trap - EXIT HUP INT TERM
if ! cleanup; then
  printf 'failed to remove temporary NICo Scout build source\n' >&2
  exit 1
fi
