#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
agent_image=${NICO_LOCAL_DPU_AGENT_BUILD_IMAGE:-localhost:5000/nico/forge-dpu-agent:nico-local}

[ "$#" -eq 1 ] || {
  echo "usage: $0 /path/to/infra-controller" >&2
  exit 2
}
infra_source=$(CDPATH= cd -- "$1" && pwd)
binary=$infra_source/target-arm64-local/aarch64-unknown-linux-gnu/release/forge-dpu-agent
[ -x "$binary" ] || {
  echo "arm64 DPU agent is missing: $binary" >&2
  exit 1
}

docker buildx build --platform linux/arm64 --target dpu-agent --push \
  --file "$example_dir/arm64-services.Dockerfile" \
  --tag "$agent_image" "$infra_source"

printf '%s\n' "$agent_image"
