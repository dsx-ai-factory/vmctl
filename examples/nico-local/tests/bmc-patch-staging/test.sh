#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
repo_root=$(cd -- "$(dirname -- "$0")/../../../.." && pwd)
lab=$repo_root/library/nico/lab/build
bmc=$repo_root/library/bmc/bmc-mock
# The shared BMC image owns the application and its build inputs. The lab
# must not stage or rebuild a second copy in its Kubernetes control plane.
if rg -n 'nico-bmc-mock|bmc/bmc-mock' "$lab/Image.pkr.hcl" "$lab/provision.sh"; then
  echo 'Control-plane image still stages or builds the BMC application' >&2
  exit 1
fi
mapfile -t patches < <(sed -n '/^for patch_file in /,/^done/p' "$bmc/build.sh" |
  sed -n 's/^  \([a-z-]*\.patch\).*/\1/p')
[[ ${#patches[@]} -gt 0 ]] || { echo 'Expected declared BMC patches' >&2; exit 1; }
for patch in "${patches[@]}"; do
  test -s "$bmc/$patch"
done
echo 'BMC application build inputs belong only to the shared BMC image'
