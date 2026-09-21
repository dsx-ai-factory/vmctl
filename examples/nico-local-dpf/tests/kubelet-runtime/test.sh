#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
cat >"$work/ip" <<'EOF'
#!/bin/sh
printf '%s\n' '5: oob_net0 inet 192.168.50.5/24 scope global oob_net0'
EOF
chmod +x "$work/ip"
printf '%s\n' 'KEEP=value' 'KUBELET_EXTRA_ARGS=--node-ip=192.0.2.1' >"$work/defaults"
for attempt in 1 2; do
  NICO_LOCAL_IP_COMMAND=$work/ip \
  NICO_LOCAL_DPU_KUBELET_DEFAULTS=$work/defaults \
  NICO_LOCAL_DPU_KUBELET_NODE_IP_ATTEMPTS=1 \
    sh "$example_dir/dpu/configure-kubelet-node-ip.sh"
  source "$work/defaults"
  [[ $KEEP == value ]]
  [[ $KUBELET_EXTRA_ARGS == '--node-ip=192.168.50.5 --runtime-request-timeout=10m' ]]
  [[ $(grep -c '^KUBELET_EXTRA_ARGS=' "$work/defaults") == 1 ]]
done
echo 'Kubelet retains its OOB address and gives emulated multi-interface sandbox setup time to finish'
