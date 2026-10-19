#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
source <(sed -n '/^validate_discovery_mode() {/,/^}/p' "$repo_root/library/nico/lab/build/attach-nico.sh")
validate_discovery_mode 'allow_insecure_discovery = false'
validate_discovery_mode '  allow_insecure_discovery = false # source-IP identity'
if validate_discovery_mode 'allow_insecure_discovery = true' 2>/dev/null; then
  echo 'DPF attachment accepted integration-test discovery' >&2; exit 1
fi
if validate_discovery_mode '# allow_insecure_discovery = false' 2>/dev/null; then
  echo 'A commented discovery setting passed attachment validation' >&2; exit 1
fi
echo 'Discovery mode configuration validation passed.'
