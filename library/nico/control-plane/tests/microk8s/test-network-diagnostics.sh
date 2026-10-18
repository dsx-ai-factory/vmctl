#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
nico_dir=$(cd -- "$test_dir/../../build" && pwd)
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
install -m 0755 "$test_dir/testdata/network-diagnostics/command.sh" "$fixture/command"
for name in kubectl ss setup; do ln -s command "$fixture/$name"; done
export KUBECTL_BIN="$fixture/kubectl"
export VM_NICO_SS_COMMAND="$fixture/ss"
export VM_NICO_NETWORK_DIAGNOSTICS_COMMAND="$nico_dir/record-network-state.sh"
export VM_NICO_DIAGNOSTIC_TEST_LOG="$fixture/calls"
export VM_NICO_DIAGNOSTIC_TEST_ATTEMPT="$fixture/attempt"
export VM_NICO_PREREQUISITE_SETUP_ATTEMPTS=2
export VM_NICO_PREREQUISITE_SETUP_RETRY_SECONDS=0
snapshot_calls=kubectl,kubectl,kubectl,kubectl,kubectl,ss

run_setup() {
  : >"$fixture/calls"
  printf '0\n' >"$fixture/attempt"
  bash "$nico_dir/install-prerequisites.sh" "$fixture/setup" values metallb "${test_mode:-dpf}" \
    >"$fixture/output" 2>&1
}

run_setup
grep -Fq 'bfb-registry NodePort 8082 30233' "$fixture/output"
grep -Fq 'HEALTHCHECK_NODEPORT:.spec.healthCheckNodePort' "$fixture/calls"
grep -Fq 'NODEPORTS:.spec.ports[*].nodePort' "$fixture/calls"
grep -Fq 'OWNERS:.metadata.ownerReferences[*].name' "$fixture/calls"
grep -Fq 'HOSTPORTS:.spec.containers[*].ports[*].hostPort' "$fixture/calls"
grep -Fq 'ALLOCATABLE_MEMORY:.status.allocatable.memory' "$fixture/calls"
grep -Fq 'MEMORY_REQUESTS:.spec.containers[*].resources.requests.memory' "$fixture/calls"
grep -Fq 'INIT_MEMORY_REQUESTS:.spec.initContainers[*].resources.requests.memory' "$fixture/calls"
grep -Fq 'OVERHEAD_MEMORY:.spec.overhead.memory' "$fixture/calls"
grep -Fq 'REASON:.status.conditions[?(@.type=="PodScheduled")].reason' "$fixture/calls"
grep -Fq 'get events --all-namespaces --field-selector type=Warning' "$fixture/calls"
grep -Fq 'nico-control-plane 33554432Ki 33030144Ki' "$fixture/output"
grep -Fq 'nico-api-replacement False Unschedulable 8Gi' "$fixture/output"
grep -Fq 'FailedScheduling 0/1 nodes are available: 1 Insufficient memory' "$fixture/output"
grep -Fqx 'ss -H -l -n -t -u -p' "$fixture/calls"
test "$(awk '{print $1}' "$fixture/calls" | paste -sd, -)" = "setup,$snapshot_calls,setup"
test "$(cat "$fixture/attempt")" = 2

export VM_NICO_DIAGNOSTIC_TEST_FAILURES=0
run_setup
test "$(wc -l <"$fixture/calls")" = 1
if grep -Fq 'bfb-registry' "$fixture/output"; then
  echo 'successful installation unexpectedly collected failure diagnostics' >&2; exit 1
fi

# Both provisioning modes exclude optional RMS, whose image is not bundled.
# Exercise the actual installer invocation rather than inspecting its source.
for test_mode in dpf pxe; do
  run_setup
  expected='setup -y --skip-rms'
  if [[ $test_mode = pxe ]]; then
    expected+=' --skip-dpf'
  fi
  expected+=' --core-values values --metallb-config metallb'
  grep -Fxq -- "$expected" "$fixture/calls"
done
unset test_mode

export VM_NICO_DIAGNOSTIC_TEST_FAILURES=2
for failure in '' kubectl events ss; do
  export VM_NICO_DIAGNOSTIC_TEST_FAIL=$failure
  if run_setup; then
    echo 'diagnostics hid an installer failure' >&2; exit 1
  else
    test "$?" = 1
  fi
  test "$(awk '{print $1}' "$fixture/calls" | paste -sd, -)" = "setup,$snapshot_calls,setup,$snapshot_calls"
  grep -Fq 'NICo prerequisite setup failed after 2 attempts' "$fixture/output"
  if [[ -n $failure ]]; then
    grep -Fq 'warning: NICo network snapshot is incomplete' "$fixture/output"
  fi
done

export VM_NICO_DIAGNOSTIC_TEST_FAIL=kubectl
: >"$fixture/calls"
if sh "$nico_dir/record-network-state.sh" >"$fixture/output" 2>&1; then
  echo 'collector concealed unavailable Kubernetes diagnostics' >&2; exit 1
fi
grep -Fqx 'ss -H -l -n -t -u -p' "$fixture/calls"
grep -Fq 'LISTEN 0 128' "$fixture/output"

# The lab image invokes the same collector on build and launch failure,
# preserving the original status even if Kubernetes diagnostics are unavailable.
lab_dir=$nico_dir/../lab
: >"$fixture/empty.env"
printf 'dpf\n' >"$fixture/mode"
printf '0\n' >"$fixture/attempt"
: >"$fixture/calls"
if VM_NICO_ENVIRONMENT_FILE="$fixture/empty.env" \
    NICO_LOCAL_PROVISIONING_MODE_FILE="$fixture/mode" \
    VM_NICO_CONFIGURE_RUNTIME_COMMAND="$fixture/setup" \
    VM_NICO_SERIAL_DEVICE="$fixture/serial" \
      sh "$lab_dir/first-boot.sh" >"$fixture/output" 2>&1; then
  echo 'network snapshot hid first-boot failure' >&2; exit 1
else
  test "$?" = 23
fi
grep -Fxq 'VM-NICO-CONTROL-PLANE/1 ERROR' "$fixture/serial"
test "$(awk '{print $1}' "$fixture/calls" | paste -sd, -)" = "setup,$snapshot_calls"

ln -s command "$fixture/uname"
: >"$fixture/calls"
if PATH="$fixture:$PATH" bash "$lab_dir/provision.sh" >"$fixture/output" 2>&1; then
  echo 'network snapshot hid lab image-build failure' >&2; exit 1
else
  test "$?" = 1
fi
test "$(awk '{print $1}' "$fixture/calls" | paste -sd, -)" = "uname,uname,$snapshot_calls"
echo 'Failure snapshots capture port allocations and scheduler diagnostics, preserve installer failures and continue when a probe fails.'
