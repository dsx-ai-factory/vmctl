#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
slice_dir=$(cd -- "$test_dir/../../cni-attachment" && pwd)
repo_root=$(cd -- "$slice_dir/../../.." && pwd)
fixture=$(mktemp -d /tmp/nico-cni-workflow-tests.XXXXXXXX)
trap 'rm -r -- "$fixture"' EXIT
for script in "$slice_dir"/*.sh "$test_dir"/*.sh; do bash -n "$script"; done
export CNI_TEST_RUNNER=$slice_dir/run.sh
export TMPDIR=$fixture
for mode in success existing create-failure wait-failure transfer-failure guest-failure incomplete-cleanup delete-failure; do
  export CNI_TEST_MODE=$mode CNI_TEST_CALLS=$fixture/$mode.calls CNI_TEST_RESERVATION=$fixture/$mode-reservation.json
  result=0
  bash "$test_dir/lifecycle-fixture.sh" > "$fixture/$mode.log" 2>&1 || result=$?
  if [[ ($mode == success && $result != 0) || ($mode != success && $result == 0) ]]; then
    cat "$fixture/$mode.log" >&2
    echo "unexpected exit $result for $mode" >&2
    exit 1
  fi
  case $mode in
    existing|create-failure|incomplete-cleanup)
      if grep -q 'kubectl delete' "$CNI_TEST_CALLS"; then
        echo "unsafe reservation cleanup in $mode" >&2
        exit 1
      fi
      ;;
    *) [[ $(grep -c 'kubectl delete' "$CNI_TEST_CALLS") == 1 ]] ;;
  esac
  if [[ -e $CNI_TEST_RESERVATION ]]; then
    jq -e '.spec.hostNetwork == true and .spec.automountServiceAccountToken == false and
      .spec.containers[0].resources.limits["nvidia.com/bf_sf"] == "1" and
      (.metadata.annotations // {} | has("k8s.v1.cni.cncf.io/networks") | not)' "$CNI_TEST_RESERVATION" >/dev/null
  fi
done
export CNI_TEST_SLICE=$slice_dir CNI_TEST_PAYLOAD=$fixture/payload
mkdir "$CNI_TEST_PAYLOAD"
for binary in ovs ovs-upstream static hardware-init mlnx-sf install-doca-openvswitch.sh; do
  cp /usr/bin/true "$CNI_TEST_PAYLOAD/$binary"
done
for mode in success validate-failure invalid-machines machine-collision network-collision up-failure transfer-failure guest-failure artifact-failure cleanup-failure; do
  export CNI_TEST_MODE=$mode CNI_TEST_CALLS=$fixture/disposable-$mode.calls
  result=0
  bash "$test_dir/disposable-fixture.sh" > "$fixture/disposable-$mode.log" 2>&1 || result=$?
  if [[ ($mode == success && $result != 0) || ($mode != success && $result == 0) ]]; then
    cat "$fixture/disposable-$mode.log" >&2
    echo "unexpected disposable exit $result for $mode" >&2
    exit 1
  fi
  case $mode in
    validate-failure|invalid-machines|machine-collision|network-collision)
      if grep -q 'down --force' "$CNI_TEST_CALLS"; then echo 'cleanup without VM ownership' >&2; exit 1; fi
      ;;
    *) [[ $(grep -c 'down --force' "$CNI_TEST_CALLS") == 1 ]] ;;
  esac
  if [[ $mode == guest-failure ]]; then grep -q 'sudo tar -cf' "$CNI_TEST_CALLS"; fi
done
# The disposable guard needs both an owned work directory and this VM's
# identity. A missing marker or copied marker from another VM must fail.
source "$slice_dir/ownership.sh"
printf '%s\n' '[{"addr_info":[]}]' > "$fixture/addresses.json"
assert_unconfigured_endpoint "$fixture/addresses.json"
printf '%s\n' '[{"addr_info":[{"family":"inet6","scope":"link","local":"fe80::1"}]}]' > "$fixture/addresses.json"
# This regression fails under the former "addr_info | length == 0" guard.
assert_unconfigured_endpoint "$fixture/addresses.json"
for address in \
  '{"family":"inet","scope":"global","local":"198.18.254.2"}' \
  '{"family":"inet","scope":"link","local":"169.254.1.1"}' \
  '{"family":"inet6","scope":"global","local":"2001:db8::1"}'; do
  jq -n --argjson address "$address" '[{addr_info:[$address]}]' > "$fixture/addresses.json"
  if assert_unconfigured_endpoint "$fixture/addresses.json"; then echo 'configured endpoint falsely accepted' >&2; exit 1; fi
done
mkdir "$fixture/ownership"
printf '%s\n' "$fixture/ownership" > "$fixture/marker"
printf '%s\n' 'machine-one' > "$fixture/machine-id"
cp "$fixture/machine-id" "$fixture/ownership/disposable-machine-id"
assert_disposable_owner "$fixture/ownership" "$fixture/marker" "$fixture/machine-id"
if assert_disposable_owner "$fixture/ownership" "$fixture/missing" "$fixture/machine-id"; then exit 1; fi
printf '%s\n' 'wrong-work-directory' > "$fixture/marker"
if assert_disposable_owner "$fixture/ownership" "$fixture/marker" "$fixture/machine-id"; then exit 1; fi
printf '%s\n' "$fixture/ownership" > "$fixture/marker"
printf '%s\n' 'machine-two' > "$fixture/machine-id"
if assert_disposable_owner "$fixture/ownership" "$fixture/marker" "$fixture/machine-id"; then exit 1; fi
(cd "$repo_root" && go test -buildvcs=false -race ./examples/nico-local-dpf/src/ovs-cni)
echo 'CNI adapter, ownership, reservation and disposable-lifecycle regressions passed.'
