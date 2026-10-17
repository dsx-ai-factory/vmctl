#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
test_dir=$(cd -- "$(dirname -- "$0")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
fixture=$(mktemp -d /tmp/nico-build-input-test.XXXXXXXX)
trap 'rm -r -- "$fixture"' EXIT
mkdir -p "$fixture/bin" "$fixture/shared inputs" "$fixture/tmp"
for command in bin/go bin/vm scripts/require-library-kvm.sh \
  library/nico/build-scout.sh library/bmc/build-inputs.sh library/dpu/build-inputs.sh \
  devices/mlx5/cmd/mlx5-device-uefi/build-rom.sh; do
  mkdir -p "$fixture/$(dirname "$command")"
  ln -s "$test_dir/command.sh" "$fixture/$command"
done
# This file belongs to the caller, not the per-build workspace.
printf 'preserve\n' >"$fixture/shared inputs/keep"

for scenario in amd64 arm64 rom-failure go-failure export-failure signal; do
  case "$scenario" in
    amd64|arm64) arch=$scenario; expected=0 ;;
    rom-failure) arch=amd64; expected=45 ;;
    go-failure) arch=amd64; expected=42 ;;
    export-failure) arch=amd64; expected=43 ;;
    signal) arch=amd64; expected=143 ;;
  esac
  input_parent="$fixture/shared inputs"
  [[ $scenario != arm64 ]] || input_parent=""
  printf 'previous DPU image\n' >"$fixture/packaged-dpu-image"
  if output=$(env TEST_SCENARIO="$scenario" TEST_LOG="$fixture/log" \
    TEST_PACKAGED_DPU_IMAGE="$fixture/packaged-dpu-image" \
    PATH="$fixture/bin:$PATH" TMPDIR="$fixture/tmp" \
    NICO_LOCAL_INPUT_DIR="$input_parent" NICO_LOCAL_CARGO_HOME="$fixture/cargo" \
    NICO_LOCAL_OVS_CNI_ARTIFACTS="$fixture" \
    NICO_LOCAL_IMAGE_ARCH="$arch" NICO_LOCAL_HOST_ARCH="$arch" \
    bash -euc '
      example_dir=$1
      stack_file=$example_dir/vm.yaml
      repo_root=$2
      VM_BIN=$repo_root/bin/vm
      nico_version=test-version
      nico_deps_build=$repo_root/library/nico/deps/build
      nico_images_build=$repo_root/library/nico/images/build
      nico_control_plane_build=$repo_root/library/nico/control-plane/build
      bmc_build=$repo_root/library/bmc/build
      source <(sed -n "/^build_native_image() {/,/^}/p; /^build_arm_image() {/,/^}/p; /^build_images() [({]$/,/^[})]$/p" "$example_dir/prepare.sh")
      export TEST_EXAMPLE_DIR=$example_dir
      build_images
      test -z "${PKR_VAR_nico_scout_binary+x}"
    ' build-input-test "$example_dir" "$fixture" 2>&1); then
    status=0
  else
    status=$?
  fi
  [[ $status == "$expected" ]] || {
    printf '%s: expected exit %s, got %s\n%s\n' "$scenario" "$expected" "$status" "$output" >&2
    exit 1
  }
  if [[ $scenario == rom-failure ]]; then
    ! grep -q '^image:' "$fixture/log"
  fi
  workspace=$(sed -n 's/^workspace://p' "$fixture/log")
  test -n "$workspace"
  test ! -e "$workspace"
  grep -Fqx preserve "$fixture/shared inputs/keep"
  if [[ $expected == 0 ]]; then
    grep -Fqx archive "$fixture/packaged-dpu-image" || {
      echo 'Control-plane build reused a stale external DPU image' >&2
      exit 1
    }
    [[ $(grep -c '^rom:built$' "$fixture/log") == 1 ]]
    [[ $(head -1 "$fixture/log") == rom:built ]]
    # Parents must still be requested explicitly, before their consumers.
    awk '
      $0 == "image:library/ubuntu-24.04-arm64:latest" {root=NR}
      $0 == "image:library/dpu:latest" {if (!root || root>=NR) exit 1; parent=NR}
      $0 == "image:nico-local-dpf/dpu-os" {if (!parent || parent>=NR) exit 1; dpu=NR}
      $0 == "image:nico-local-dpf/control-plane:latest" {if (!dpu || dpu>=NR) exit 1; checked=1}
      END {if (!checked) exit 1}
    ' "$fixture/log"
    # Assert the firmware helper we must embed, rather than a brittle total
    # that changes whenever unrelated build inputs are added or removed.
    [[ $(grep -c '^go:arm64:firmware-media$' "$fixture/log") == 1 ]]
  fi
  : >"$fixture/log"
done
echo 'Build inputs preserve architectures, parent order, absent export targets, and cleanup on success/failure/signals'
