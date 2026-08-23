#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

[ "$#" -eq 1 ] || {
  echo "usage: $0 /path/to/infra-controller" >&2
  exit 2
}

source_dir=$(CDPATH= cd -- "$1" && pwd)
builder_image=${NICO_ARM64_BUILDER_IMAGE:-build-artifacts-container-cross-aarch64:latest}
target_dir=$source_dir/target-arm64-local
cargo_home=${CARGO_HOME:-$HOME/.cargo}
release_dir=$target_dir/aarch64-unknown-linux-gnu/release

complete=true
for binary in forge-scout forge-dpu-agent forge-dhcp-server; do
  [ -x "$release_dir/$binary" ] || complete=false
done
[ "$complete" = false ] || exit 0

if ! docker image inspect "$builder_image" >/dev/null 2>&1; then
  docker build "$source_dir/dev/docker" \
    --file "$source_dir/dev/docker/Dockerfile.build-artifacts-container-cross-aarch64" \
    --tag "$builder_image"
fi

mkdir -p "$target_dir"
docker run --rm \
  --volume "$source_dir:/carbide" \
  --user "$(id -u):$(id -g)" \
  --env CARGO_HOME=/cargo \
  --env CARGO_TARGET_DIR=/carbide/target-arm64-local \
  --volume "$cargo_home:/cargo" \
  "$builder_image" \
  cargo build --locked --release --target=aarch64-unknown-linux-gnu \
    --bin forge-scout --bin forge-dpu-agent --bin forge-dhcp-server

docker run --rm \
  --volume "$source_dir:/carbide" \
  --user "$(id -u):$(id -g)" \
  "$builder_image" \
  aarch64-linux-gnu-strip \
    /carbide/target-arm64-local/aarch64-unknown-linux-gnu/release/forge-scout \
    /carbide/target-arm64-local/aarch64-unknown-linux-gnu/release/forge-dpu-agent \
    /carbide/target-arm64-local/aarch64-unknown-linux-gnu/release/forge-dhcp-server
