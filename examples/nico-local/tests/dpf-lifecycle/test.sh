#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
kubelet_node_ip=$example_dir/dpu/build/configure-kubelet-node-ip.sh

(cd "$repo_root" && go test ./library/dpu/build/cmd/firmware-media)

fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
cat >"$fixture/ip" <<'EOF'
#!/bin/sh
set -eu
[ "$*" = '-4 -o address show dev oob_net0 scope global' ]
printf '%s\n' '5: oob_net0 inet 192.168.50.5/24 brd 192.168.50.255 scope global oob_net0'
EOF
chmod +x "$fixture/ip"
NICO_LOCAL_IP_COMMAND=$fixture/ip \
NICO_LOCAL_DPU_KUBELET_DEFAULTS=$fixture/kubelet-defaults \
NICO_LOCAL_DPU_KUBELET_NODE_IP_ATTEMPTS=1 \
  sh "$kubelet_node_ip" >/dev/null
grep -Fqx 'KUBELET_EXTRA_ARGS=--node-ip=192.168.50.5' \
  "$fixture/kubelet-defaults"

echo 'Firmware-media tests and kubelet node address configuration passed.'
