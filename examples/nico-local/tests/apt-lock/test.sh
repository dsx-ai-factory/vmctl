#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)

# Execute the scripts' actual install commands with a held-lock model, without
# invoking apt or touching the development host's package database.
apt_get_calls=0
apt-get() {
  local wait_for_lock=false arg
  for arg in "$@"; do
    [[ $arg != DPkg::Lock::Timeout=900 ]] || wait_for_lock=true
  done
  if [[ $wait_for_lock != true ]]; then
    echo 'package install would fail immediately while unattended upgrades hold the dpkg lock' >&2
    return 100
  fi
  apt_get_calls=$((apt_get_calls + 1))
}
work=/unused-fixture
for script in install-kubernetes.sh install-doca-openvswitch.sh; do
  commands=$(awk '
    /^apt-get .* install / {inside=1}
    inside {print}
    inside && !/\\$/ {inside=0}
  ' "$example_dir/dpu/build/$script")
  [[ -n $commands ]]
  eval "$commands"
done
[[ $apt_get_calls == 3 ]]
echo 'DPU package installs wait for a bounded dpkg lock interval'
