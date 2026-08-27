#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

if [ "$#" -ne 0 ]; then
  echo "usage: $0" >&2
  exit 2
fi

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$script_dir/../.." && pwd)
. "$repo_root/library/bmc/bmc-mock/source.env"
short_commit=$(printf '%s' "$BMC_MOCK_UPSTREAM_COMMIT" | cut -c1-12)
registry=${NICO_LOCAL_REGISTRY:-localhost:5000/nico}
tag=${NICO_LOCAL_BMC_TAG:-nico-local-$short_commit-vm$BMC_MOCK_DOWNSTREAM_REVISION}
"$repo_root/library/bmc/bmc-mock/build.sh" "$registry/bmc-mock:$tag"
printf '%s\n' "$registry/bmc-mock:$tag"
