#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run inside the example control-plane VM. Publishes only to its lab registry.
set -euo pipefail
[[ $# == 1 && -d $1 ]] || { echo 'usage: publish.sh LINKED_BUILD_DIRECTORY' >&2; exit 2; }
artifacts=$(realpath -- "$1")
script_dir=$(cd -- "$(dirname -- "$0")" && pwd)
source_image=$(<"$artifacts/cni-image.ref")
expected_id=$(<"$artifacts/cni-image.id")
[[ $source_image =~ ^localhost/nico-local-ovs-cni:[0-9a-f]{16}$ &&
  $expected_id =~ ^sha256:[0-9a-f]{64}$ ]] || {
  echo 'invalid packaged CNI image identity' >&2; exit 1;
}
[[ $(bash "$script_dir/archive-config-id.sh" "$artifacts/cni-image.tar.gz") == "$expected_id" ]] || {
  echo 'packaged CNI image differs from the validated build' >&2; exit 1;
}
work=$(mktemp -d /var/tmp/nico-cni-publish.XXXXXXXX)
cleanup() {
  local status=$?
  trap - EXIT
  if ! rm -r -- "$work"; then echo "failed to remove publisher workspace: $work" >&2; status=1; fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
mkdir "$work/docker-config"
docker_cmd() { docker --config "$work/docker-config" "$@"; }
repository=nico/nico-local-ovs-cni
tag=${source_image##*:}
docker_cmd load --input "$artifacts/cni-image.tar.gz"
docker_cmd tag "$source_image" "localhost:32000/$repository:$tag"
docker_cmd push "localhost:32000/$repository:$tag"
manifest() {
  curl --fail --silent --show-error --max-time 30 \
    -H 'Accept: application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json' \
    "http://localhost:32000/v2/$repository/manifests/$1" -o "$work/manifest.json"
}
manifest "$tag"
if jq -e 'has("manifests")' "$work/manifest.json" >/dev/null; then
  child=$(jq -er '[.manifests[] | select(.platform.os == "linux" and .platform.architecture == "arm64")]
    | if length == 1 then .[0].digest else error("expected one ARM64 image manifest") end' "$work/manifest.json")
  [[ $child =~ ^sha256:[0-9a-f]{64}$ ]] || { echo 'invalid ARM64 manifest digest' >&2; exit 1; }
  manifest "$child"
  actual=$(sha256sum "$work/manifest.json")
  [[ sha256:${actual%% *} == "$child" ]] || { echo 'registry manifest digest mismatch' >&2; exit 1; }
fi
jq -e --arg expected "$expected_id" '.schemaVersion == 2 and .config.digest == $expected
  and (.layers | length > 0)' "$work/manifest.json" >/dev/null || {
  echo 'registry CNI manifest does not reference the validated image config' >&2; exit 1;
}
digest=$(sha256sum "$work/manifest.json")
reference=192.168.50.250:32000/$repository@sha256:${digest%% *}
printf '%s\n' "$reference" > "$artifacts/cni-cluster.ref"
echo "Published validated CNI image: $reference"
