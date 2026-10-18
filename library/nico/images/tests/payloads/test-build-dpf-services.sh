#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
test_dir=$(cd -- "$(dirname -- "$0")" && pwd)
script=$test_dir/../../build/build-dpf-services.sh
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
export NICO_DPF_TEST_FIXTURE=$fixture
export PATH="$fixture/bin:$PATH"
mkdir -p "$fixture/bin" "$fixture/source/target-arm64-local/aarch64-unknown-linux-gnu/release"
cp -R "$test_dir/testdata/dpf-services/source/." "$fixture/source/"
install -m 0755 "$test_dir/testdata/dpf-services/docker" "$fixture/bin/docker"
install -m 0755 "$test_dir/testdata/dpf-services/helm" "$fixture/bin/helm"
install -m 0755 /bin/true "$fixture/source/target-arm64-local/aarch64-unknown-linux-gnu/release/carbide-fmds"
for chart in nico-dpu-agent nico-dhcp-server nico-fmds nico-otelcol; do
  mkdir -p "$fixture/source/bluefield/charts/$chart"
done
upstream=$fixture/source/bluefield/containers/carbide-fmds/Dockerfile
sha256sum "$upstream" > "$fixture/upstream.sha256"
for NICO_DPF_TEST_CASE in success build-failure; do
  export NICO_DPF_TEST_CASE
  : > "$fixture/calls"
  status=0
  sh "$script" "$fixture/source" > "$fixture/output" 2>&1 || status=$?
  if [[ $NICO_DPF_TEST_CASE == success ]]; then
    [[ $status == 0 ]] || { cat "$fixture/output" >&2; exit 1; }
    [[ $(grep -c '^image ' "$fixture/calls") == 3 ]]
    [[ $(grep -c '^chart ' "$fixture/calls") == 4 ]]
  else
    [[ $status == 23 ]] || { cat "$fixture/output" >&2; exit 1; }
    [[ $(wc -l < "$fixture/calls") == 1 ]]
  fi
  test ! -e "$(<"$fixture/context")"
  sha256sum --check --strict "$fixture/upstream.sha256" >/dev/null
  test ! -e "$fixture/source/target"
done
echo 'DPF packaging uses unchanged upstream FMDS Dockerfile and preserves binary bytes; staged files are cleaned on success/failure.'
