#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ $# == 1 && -d $1 ]] || { echo 'usage: build-image.sh LINKED_BUILD_DIRECTORY' >&2; exit 2; }
output=$(realpath -- "$1")
slice_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
(cd "$output" && sha256sum -c SHA256SUMS)
[[ ! -e $output/cni-image.tar.gz && ! -e $output/cni-image.ref ]]
work=$(mktemp -d /tmp/nico-cni-image-build.XXXXXXXX)
install -d "$work/docker-config" "$work/stock" "$work/packaged"
export BUILDX_GIT_INFO=false BUILDX_GIT_LABELS=false BUILDX_GIT_CHECK_DIRTY=false
export BUILDX_NO_DEFAULT_ATTESTATIONS=1
containers=()
docker_cmd() { docker --config "$work/docker-config" "$@"; }
cleanup() {
  local result=$?
  trap - EXIT INT TERM
  for container in "${containers[@]}"; do
    if ! docker_cmd rm "$container"; then echo "failed to remove inspection container $container" >&2; result=1; fi
  done
  echo "Image-build evidence retained: $work"
  exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
digest=$(sha256sum "$output/ovs")
image=localhost/nico-local-ovs-cni:${digest:0:16}
base=nvcr.io/nvidia/doca/ovs-cni-plugin@sha256:162caeb599709a48bd847beadd9ea158b657158b64a7313ef9d9ea8862ead41e
# Explicit local context; public anonymous base pull; no Git metadata or push.
docker_cmd build --platform linux/arm64 --provenance=false --progress plain \
  -f "$output/Containerfile" -t "$image" "$output"
docker_cmd pull --platform linux/arm64 "$base"
stock=$(docker_cmd create --platform linux/arm64 "$base" /bin/true)
containers+=("$stock")
packaged=$(docker_cmd create --platform linux/arm64 "$image" /bin/true)
containers+=("$packaged")
for file in marker ovs-mirror-producer ovs-mirror-consumer source-code.tar.gz .version; do
  docker_cmd cp "$stock:/$file" "$work/stock/$file"
  docker_cmd cp "$packaged:/$file" "$work/packaged/$file"
  cmp "$work/stock/$file" "$work/packaged/$file"
done
docker_cmd cp "$packaged:/ovs" "$work/packaged/ovs"
cmp "$output/ovs" "$work/packaged/ovs"
(
  cd "$work/packaged"
  sha256sum ovs marker ovs-mirror-producer ovs-mirror-consumer source-code.tar.gz .version
) | tee "$output/image-files.sha256"
docker_cmd image save "$image" | gzip -1 > "$output/cni-image.tar.gz"
bash "$slice_dir/archive-config-id.sh" "$output/cni-image.tar.gz" > "$output/cni-image.id"
printf '%s\n' "$image" > "$output/cni-image.ref"
echo "PASS: packaged $image; upstream marker/mirrors/source/version unchanged; no container was started"
