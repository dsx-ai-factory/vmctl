#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
. "$example_dir/topology.sh"
VM_BIN=${VM_BIN:-$(command -v vm)}
namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}
checks=$(cat "$example_dir/tests/vendor-flint/guest.sh")
pods=$(VM_BIN="$VM_BIN" "$example_dir/guest-dpu-kubectl.sh" get pods -n "$namespace" \
  -l app.kubernetes.io/name=nico-dpu-agent -o json)
for ((number=1; number<=NICO_LOCAL_HOST_COUNT; number++)); do
  machine=nico-local-dpf-dpu-$number
  node=$("$VM_BIN" shell "$machine" -- hostname)
  pod=$(jq -er --arg node "$node" '
    [.items[] | select(.spec.nodeName == $node and .metadata.deletionTimestamp == null)] |
    if length == 1 then .[0].metadata.name else error("expected one NICo agent on " + $node) end
  ' <<<"$pods")
  jq -e --arg pod "$pod" '
    .items[] | select(.metadata.name == $pod) |
    any(.status.initContainerStatuses[]?;
      .name == "nico-dpu-agent-init" and .state.terminated.exitCode == 0) and
    ([.spec.initContainers[] | select(.name == "nico-dpu-agent-init") | .image] ==
     [.spec.containers[] | select(.name == "nico-dpu-agent") | .image])
  ' <<<"$pods" >/dev/null
  host_report=$("$VM_BIN" shell "$machine" -- sudo bash -c "$checks")
  VM_BIN="$VM_BIN" "$example_dir/guest-dpu-kubectl.sh" exec -n "$namespace" \
    "$pod" -c nico-dpu-agent -- bash -ec \
    'test "$(command -v flint)" = /usr/bin/flint; dpkg-query -S /usr/bin/flint; flint -v'
  agent_report=$(VM_BIN="$VM_BIN" "$example_dir/guest-dpu-kubectl.sh" exec -n "$namespace" \
    "$pod" -c nico-dpu-agent -- cat /data/hw_output.json)
  host_mac=$(awk '/^Base MAC:/ {print $3}' <<<"$host_report")
  agent_mac=$(jq -er '.dpu_info.factory_mac_address | ascii_downcase | gsub(":"; "")' <<<"$agent_report")
  host_version=$(sed -n 's/^FW Version:[[:space:]]*//p' <<<"$host_report")
  host_date=$(sed -n 's/^FW Release Date:[[:space:]]*//p' <<<"$host_report")
  jq -e --arg version "$host_version" --arg date "$host_date" '
    .dpu_info.firmware_version == $version and .dpu_info.firmware_date == $date
  ' <<<"$agent_report" >/dev/null
  [[ -n $host_mac && $host_mac == "$agent_mac" ]] || {
    echo "Vendor Flint factory identity differs between $machine and its NICo agent" >&2
    exit 1
  }
  printf '%s vendor Flint factory MAC: %s\n' "$machine" "$host_mac"
done
echo 'Vendor MFT inventory agrees in all DPU operating systems and NICo agent containers'
