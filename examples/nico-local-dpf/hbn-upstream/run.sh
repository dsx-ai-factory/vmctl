#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Invoke an already-built, unmodified upstream suite. No builds, Git, repair
# loops, chart patches, or reset operations are hidden in this driver.
set -euo pipefail
umask 077
directory=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
source "$directory/fixture.sh"
scenario=${1:?traffic or recovery required}
suite=$(realpath "${2:?upstream test/e2e directory required}")
binary=$(realpath "${3:?prebuilt upstream e2e.test required}")
config=$(realpath "${4:?upstream fixture configuration required}")
output=${5:?new result directory required}
case "$scenario" in
  traffic) focus='create HBN only DPU chain and verify performance$' ;;
  recovery) focus='create HBN only DPU chain and verify performance after killing HBN$' ;;
  *) echo 'Select traffic or recovery; dry-run is not supported by this pinned suite' >&2; exit 2 ;;
esac
: "${KUBECONFIG:?management-cluster kubeconfig required}"
: "${HBN_E2E_SHA256:?expected SHA256 of the unchanged upstream binary required}"
[[ $HBN_E2E_SHA256 =~ ^[a-f0-9]{64}$ && -x $binary && -s $config && ! -e $output ]]
printf '%s  %s\n' "$HBN_E2E_SHA256" "$binary" | sha256sum --check --strict
exec 9>"${HBN_TEST_LOCK:-/run/lock/nico-hbn-upstream.lock}"
flock --nonblock 9 || { echo 'A previous test or fixture operation still owns this lab' >&2; exit 1; }
fresh_preflight
hardware_preflight
mkdir -m 0700 "$output"
output=$(realpath "$output")
trap 'status=$?; printf "%s\n" "$status" > "$output/exit-code"; exit "$status"' EXIT
sha256sum "$binary" "$config" > "$output/inputs.sha256"
export ARTIFACTS_DIR="$output/artifacts" DPF_E2E_COLLECT_RESOURCES=true
cd "$suite"
# Keep before/after suite cleanup disabled only because fresh_preflight has
# checked the genuinely unprovisioned fixture. Native case cleanup remains on.
# In particular, the driver cannot run against the retained 14-service state.
"$binary" -test.v -test.timeout=0 \
  "-e2e.testKubeconfig=$KUBECONFIG" "-e2e.config=$config" \
  -e2e.skip-cleanup.suite-before -e2e.skip-cleanup.suite-after \
  '-ginkgo.label-filter=DPFSystem && SDN && !SNAP && !DPFVPCOVN' \
  "-ginkgo.focus=$focus" -ginkgo.timeout=30m -ginkgo.fail-fast=false -ginkgo.no-color -ginkgo.v \
  "-ginkgo.json-report=$output/results.json" "-ginkgo.junit-report=$output/results.xml" \
  > "$output/console.log" 2>&1
