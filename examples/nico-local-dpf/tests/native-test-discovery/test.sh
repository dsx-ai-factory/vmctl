#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
repo_root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../../../.." && pwd)
catalog=$(bash "$repo_root/examples/run-test.sh" --list)
for name in native-pci native-switchdev; do
  if grep -Fxq "nico-local-dpf/$name" <<<"$catalog"; then
    printf 'Live DPU check entered the host-safe test catalog: %s\n' "$name" >&2
    exit 1
  fi
  bash -n "$repo_root/examples/nico-local-dpf/tests/$name/live-test.sh"
done
printf 'Live DPU checks stay outside the host-safe example catalog.\n'
