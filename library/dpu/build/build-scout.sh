#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Runs inside the image builder, after vm's source-input cache lookup.
set -euo pipefail
[[ $# == 2 ]] || { echo "usage: $0 REVISION_FILE OUTPUT" >&2; exit 2; }
revision=$(<"$1")
[[ $revision =~ ^[0-9a-f]{40}$ ]] || { echo 'Scout requires a resolved NICo commit SHA' >&2; exit 2; }
output=$2
script_dir=$(cd -- "$(dirname -- "$0")" && pwd)
source "$script_dir/scout-toolchain.env"
[[ $(uname -m) == aarch64 ]] || { echo 'Scout must be built in the ARM64 DPU image' >&2; exit 1; }
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y --no-install-recommends ca-certificates curl git build-essential \
  cmake pkg-config libclang-dev libudev-dev libssl-dev libtss2-dev mold unzip xz-utils
work=$(mktemp -d /var/tmp/dpu-scout.XXXXXX)
trap 'rm -rf -- "$work"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
curl --fail --silent --show-error --location --retry 3 \
  "https://static.rust-lang.org/dist/rust-${RUST_VERSION}-aarch64-unknown-linux-gnu.tar.xz" -o "$work/rust.tar.xz"
printf '%s  %s\n' "$RUST_SHA256" "$work/rust.tar.xz" | sha256sum --check --status
tar -xJf "$work/rust.tar.xz" -C "$work"
"$work/rust-${RUST_VERSION}-aarch64-unknown-linux-gnu/install.sh" \
  --prefix="$work/toolchain" --without=rust-docs --disable-ldconfig
curl --fail --silent --show-error --location --retry 3 \
  "https://github.com/protocolbuffers/protobuf/releases/download/v${PROTOC_VERSION}/protoc-${PROTOC_VERSION}-linux-aarch_64.zip" -o "$work/protoc.zip"
printf '%s  %s\n' "$PROTOC_SHA256" "$work/protoc.zip" | sha256sum --check --status
unzip -q "$work/protoc.zip" -d "$work/protobuf"
source_dir=$work/infra-controller
git init "$source_dir" >/dev/null
git -C "$source_dir" remote add origin https://github.com/NVIDIA/infra-controller.git
git -C "$source_dir" fetch --depth 1 --no-tags origin "$revision"
git -C "$source_dir" checkout --detach "$revision"
# Scout's Rust dependency graph is locked by this revision's Cargo.lock.
export PATH="$work/toolchain/bin:$work/protobuf/bin:$PATH"
export CARGO_HOME="$work/cargo" CARGO_TARGET_DIR="$work/target" VERSION=v0.0.0-vm
# The linker is part of this image's build dependencies, not a host Docker tag.
printf '#!/bin/sh\nexec gcc -fuse-ld=mold "$@"\n' >"$work/cc-mold"
chmod 0755 "$work/cc-mold"
export CARGO_TARGET_AARCH64_UNKNOWN_LINUX_GNU_LINKER="$work/cc-mold"
(cd "$source_dir" && cargo build --locked --release --target aarch64-unknown-linux-gnu --bin forge-scout)
scout=$work/target/aarch64-unknown-linux-gnu/release/forge-scout
strip "$scout"
readelf -h "$scout" | grep -Eq 'Machine:[[:space:]]+AArch64'
install -D -m 0755 "$scout" "$output"
