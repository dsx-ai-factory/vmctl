#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

[ "$#" -eq 1 ] || {
  echo "usage: $0 OUTPUT" >&2
  exit 2
}
output=$1
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$script_dir/dpf-source.env"

case "$DPF_DPU_AGENT_UPSTREAM_TAG" in
  v[0-9]*.[0-9]*.[0-9]*) ;;
  *) echo "invalid DPF DPU-agent source tag" >&2; exit 2 ;;
esac
case "$DPF_DPU_AGENT_UPSTREAM_SHA256" in
  *[!0-9a-f]*|'') echo "invalid DPF DPU-agent source digest" >&2; exit 2 ;;
esac
[ "${#DPF_DPU_AGENT_UPSTREAM_SHA256}" -eq 64 ] || {
  echo "invalid DPF DPU-agent source digest length" >&2
  exit 2
}

work_dir=$(mktemp -d "${TMPDIR:-/tmp}/nico-local-dpf-agent.XXXXXX")
cleanup() {
  rm -rf -- "$work_dir"
}
trap cleanup EXIT HUP INT TERM
archive=$work_dir/source.tar.gz
curl --fail --silent --show-error --location \
  "https://github.com/NVIDIA/doca-platform/archive/refs/tags/$DPF_DPU_AGENT_UPSTREAM_TAG.tar.gz" \
  --output "$archive"
printf '%s  %s\n' "$DPF_DPU_AGENT_UPSTREAM_SHA256" "$archive" | sha256sum --check --status
tar -xzf "$archive" -C "$work_dir"
source_dir=$work_dir/doca-platform-${DPF_DPU_AGENT_UPSTREAM_TAG#v}
patch -d "$source_dir" -p1 <"$script_dir/nico-local-qemu-dpuagent.patch"

output_dir=$(dirname -- "$output")
[ -d "$output_dir" ] || install -d -m 0755 "$output_dir"
(
  cd "$source_dir"
  go test ./internal/provisioning/dpuagent/operations/nvconfig
  CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
    go build -buildvcs=false -trimpath -o "$output" ./cmd/dpuagent
)
chmod 0755 "$output"

trap - EXIT HUP INT TERM
if ! cleanup; then
  echo "failed to remove temporary DPF DPU-agent source" >&2
  exit 1
fi
