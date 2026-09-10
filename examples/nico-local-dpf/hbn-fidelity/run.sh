#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

slice_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo_root=$(cd -- "$slice_dir/../../.." && pwd)
case "$*" in
  '') HBN_FIDELITY_TOPOLOGY=direct ;;
  --tor) HBN_FIDELITY_TOPOLOGY=tor ;;
  *) echo "usage: bash $0 [--tor]" >&2; exit 2 ;;
esac
export HBN_FIDELITY_TOPOLOGY
[[ $(uname -m) == aarch64 ]] || {
  echo 'This slice requires an ARM64 VM host with KVM; run it on Spark.' >&2
  exit 1
}
[[ -r /dev/kvm && -w /dev/kvm ]] || {
  echo 'KVM is unavailable; this slice does not fall back to TCG.' >&2
  exit 1
}
for dependency in vm jq tar sed awk; do
  command -v "$dependency" >/dev/null || { echo "missing command: $dependency" >&2; exit 1; }
done
# Agents must first confirm that this installed client matches the user daemon.
# Do not set PATH to a checkout's build/bin for this workflow.
source "$slice_dir/lifecycle.sh"
run_slice
