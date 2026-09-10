#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
source <(sed -n '/^configure_flannel_interface() {/,/^}/p' "$example_dir/provision-dpf.sh")
namespace=dpf-operator-system
host_kube() {
  case "$1 $2" in
    'get dpuservice/flannel') printf '%s\n' "$service" ;;
    'patch dpuservice/flannel')
      jq -e --argjson expected "$expected" \
        '.spec.helmChart.values.flannel.flannel.args == $expected' <<<"${!#}" >/dev/null
      patches=$((patches + 1)) ;;
    *) echo "Unexpected owner operation: $*" >&2; return 1 ;;
  esac
}
dpu_kube() { echo 'Do not patch the Argo-owned Flannel DaemonSet' >&2; return 1; }
disable_application_self_heal() { echo 'Do not disable Argo reconciliation' >&2; return 1; }
for args in null '["--ip-masq","--kube-subnet-mgr","--healthz-port=9099"]' \
  '["--ip-masq","--kube-subnet-mgr","--iface=oob_net0"]'; do
  service=$(jq -cn --argjson args "$args" '{spec:{helmChart:{values:{flannel:{flannel:{args:$args}}}}}}')
  expected=$(jq -cn --argjson args "$args" \
    '($args // ["--ip-masq","--kube-subnet-mgr"]) | map(select(. != "--iface=oob_net0")) + ["--iface=oob_net0"]')
  patches=0
  configure_flannel_interface
  [[ $patches == 1 ]]
done
echo 'Flannel interface selection belongs to its DPUService chart values, with Argo reconciliation intact'
