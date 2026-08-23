#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

if [ "$#" -ne 1 ]; then
  echo "usage: $0 /path/to/infra-controller" >&2
  exit 2
fi

source_dir=$(CDPATH= cd -- "$1" && pwd)
dockerfile=$source_dir/crates/bmc-mock/Dockerfile
[ -f "$dockerfile" ] || {
  echo "infra-controller checkout is missing crates/bmc-mock/Dockerfile" >&2
  exit 1
}

registry=${NICO_LOCAL_REGISTRY:-localhost:5000/nico}
tag=${NICO_LOCAL_BMC_TAG:-nico-local}
docker buildx build --platform linux/amd64 --push \
  --build-arg VERSION=nico-local \
  --build-arg CI_COMMIT_SHORT_SHA=nico-local \
  --file "$dockerfile" \
  --tag "$registry/bmc-mock:$tag" \
  "$source_dir"
printf '%s\n' "$registry/bmc-mock:$tag"
