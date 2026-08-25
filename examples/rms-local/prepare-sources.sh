#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
sim_pods=${SIM_PODS_SOURCE:-$repo_root/../sim-pods}

[ -x "$sim_pods/scripts/prepare-sources.sh" ] || {
  echo "sim-pods source preparation workflow is missing: $sim_pods/scripts/prepare-sources.sh" >&2
  exit 1
}

# Source preparation is intentionally separate from image construction. These
# commands perform Git operations and must only be run with explicit approval.
"$sim_pods/scripts/prepare-sources.sh" stratum
"$sim_pods/scripts/prepare-sources.sh" rms_rebase
