#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example=$(cd -- "$(dirname -- "$0")" && pwd)
"$example/scripts/check-host.sh"
admin_configs=$(python3 - "$example/vm.yaml" <<'PYTHON'
import sys, yaml
with open(sys.argv[1]) as stream:
    config = yaml.safe_load(stream)
roles = {'dpf/infrastructure', 'dpf/management', 'dpf/control-plane', 'dpf/host', 'dpf/probe'}
for name, machine in config['vms'].items():
    if machine['image'].split(':')[0] in roles:
        nic = machine['nics'][0]
        print(name, nic['ip'], nic['mac'])
PYTHON
)
while read -r name address mac; do
  vm cp "$example/scripts/configure-admin.sh" "$name:/tmp/dpf-configure-admin.sh" </dev/null
  vm shell "$name" -- sudo bash /tmp/dpf-configure-admin.sh "$address" "$mac" </dev/null
done <<<"$admin_configs"
vm cp "$example/scripts/configure-infrastructure.sh" dpf-infrastructure:/tmp/dpf-infrastructure.sh
vm shell dpf-infrastructure -- sudo bash /tmp/dpf-infrastructure.sh
for name in management dpu-cp host-1 host-2; do
  vm cp "$example/scripts/bootstrap-node.sh" "dpf-$name:/tmp/dpf-bootstrap-node.sh"
done
vm shell dpf-management -- sudo bash /tmp/dpf-bootstrap-node.sh management 192.168.50.10 management
vm shell dpf-dpu-cp -- sudo bash /tmp/dpf-bootstrap-node.sh control-plane 192.168.50.11 dpu-control-plane
umask 077
join_file=$(mktemp)
trap 'rm -f -- "$join_file"' EXIT
vm shell dpf-management -- sudo kubeadm token create --print-join-command >"$join_file"
for i in 1 2; do
  vm shell "dpf-host-$i" -- sudo bash /tmp/dpf-bootstrap-node.sh host "192.168.50.$((30+i))" "worker$i"
  vm cp "$join_file" "dpf-host-$i:/tmp/dpf-join.sh"
  vm shell "dpf-host-$i" -- sudo bash -c 'if ! test -f /etc/kubernetes/kubelet.conf; then bash /tmp/dpf-join.sh; fi; rm -f /tmp/dpf-join.sh'
done
vm cp "$example/scripts/install-operator.sh" dpf-management:/tmp/dpf-install-operator.sh
vm shell dpf-management -- sudo bash /tmp/dpf-install-operator.sh
