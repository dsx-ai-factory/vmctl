#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

dhcp_image=${NICO_DHCP_SERVER_BUILD_IMAGE:?NICO_DHCP_SERVER_BUILD_IMAGE is required}

[ "$#" -eq 1 ] || {
  echo "usage: $0 /path/to/infra-controller" >&2
  exit 2
}
infra_source=$(CDPATH= cd -- "$1" && pwd)
binary=$infra_source/target-arm64-local/aarch64-unknown-linux-gnu/release/forge-dhcp-server
[ -x "$binary" ] || {
  echo "arm64 DHCP server is missing: $binary" >&2
  exit 1
}

# Stage the cross-built binary at the path NICo's unmodified Dockerfile uses.
build_dir=$(mktemp -d /tmp/nico-dhcp-payload.XXXXXX)
cleanup() {
  status=$?
  trap - EXIT
  if ! rm -r -- "$build_dir"; then
    echo "failed to remove temporary DHCP build files: $build_dir" >&2
    status=1
  fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
install -D -m 0755 "$binary" \
  "$build_dir/target/aarch64-unknown-linux-gnu/release/forge-dhcp-server"
docker buildx build --platform linux/arm64 --push \
  --file "$infra_source/bluefield/containers/forge-dhcp-server/Dockerfile" \
  --tag "$dhcp_image" "$build_dir"

printf '%s\n' "$dhcp_image"
