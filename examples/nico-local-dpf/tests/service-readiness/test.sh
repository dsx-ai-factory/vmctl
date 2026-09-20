#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
fixture=$(jq -n '{items:[range(1;3) | {
  metadata:{name:("service-" + tostring)},
  spec:{nodeName:("node-" + tostring),containers:[{name:"service",image:"registry/nico/service:nico-local"}]},
  status:{phase:"Running",conditions:[{type:"Ready",status:"True"}],
    containerStatuses:[{name:"service",ready:true}]}
}]}')
check() {
  jq -e --argjson count 2 --arg image /service:nico-local \
    -f "$example_dir/dpu/ready-service-nodes.jq" >/dev/null
}
check <<< "$fixture"
for mutation in \
  '.items[1].status.phase = "Pending"' \
  '.items[1].status.conditions[0].status = "False"' \
  '.items[1].status.containerStatuses[0].ready = false' \
  '.items[1].status.containerStatuses = []' \
  '.items[1].metadata.deletionTimestamp = "2026-09-10T00:00:00Z"' \
  '.items[1].spec.nodeName = "node-1"' \
  '.items[1].spec.containers[0].image = "registry/other:nico-local"' \
  '.items[1].spec.containers += [{name:"sidecar",image:"sidecar"}]'; do
  if jq "$mutation" <<< "$fixture" | check; then
    printf 'Incorrectly accepted unhealthy or incomplete service placement: %s\n' "$mutation" >&2
    exit 1
  fi
done
# An old terminating pod does not invalidate a healthy replacement.
jq '.items += [.items[0] | .metadata.deletionTimestamp = "2026-09-10T00:00:00Z" |
  .status.containerStatuses[0].ready = false]' <<< "$fixture" | check
grep -Fq 'dpu/ready-service-nodes.jq' "$example_dir/verify-dpf.sh"
echo 'Service readiness rejects merely scheduled, unhealthy, terminating and duplicate-node pods'
