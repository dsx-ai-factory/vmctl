#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Caller owns stack startup, artifact collection and unconditional cleanup.
set -euo pipefail
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo=$(cd -- "$fixture/../../../.." && pwd)
scripts="$repo/examples/dpf/scripts"
previous_release=${1:-}
if [[ -n $previous_release ]]; then
    # Only the separately pinned previous release is an upgrade baseline.
    (cd "$previous_release" && printf '%s  %s\n' \
        1e1dd5b889733bc81a965b6a75a12c846de6ef16ee13a71dbd0fd5f3408ccf02 v25.10.1.tar.gz | sha256sum -c -)
fi
# stack up has already checked the initial image's readiness. Its NoCloud
# drive must be absent when the BFB's own DPF cloud-init seed first boots:
# cloud-init otherwise merges the drive last and replaces DPF's user-data.
# This initial disposable disk will be replaced by the installer. Force its
# stop because the seed image does not reliably handle the virtual power button.
# Installed-DPU reboot verification continues to require actual guest shutdown.
for n in 1 2; do
    vm kill "rshim-dpf-dpu-$n"
    vm machine detach-config-drive "rshim-dpf-dpu-$n"
    vm start "rshim-dpf-dpu-$n"
done
for tuple in 'management 10 0a' 'dpu-cp 11 0b' 'host-1 31 1f' 'host-2 32 20'; do
    read -r name address suffix <<<"$tuple"
    vm cp "$scripts/configure-admin.sh" "rshim-dpf-$name:/tmp/dpf-configure-admin.sh"
    vm shell "rshim-dpf-$name" -- sudo bash /tmp/dpf-configure-admin.sh "192.168.50.$address/24" "02:dd:50:00:00:$suffix"
    vm cp "$scripts/bootstrap-node.sh" "rshim-dpf-$name:/tmp/dpf-bootstrap-node.sh"
    if [[ $name == host-* ]]; then
        vm cp "$fixture/host-bridge.py" "rshim-dpf-$name:/tmp/host-bridge.py"
        vm cp "$fixture/configure-host-bridge.sh" "rshim-dpf-$name:/tmp/rshim-configure-host-bridge.sh"
        vm shell "rshim-dpf-$name" -- sudo bash /tmp/rshim-configure-host-bridge.sh
    fi
done
if [[ -n $previous_release ]]; then
    bash "$fixture/prepare-legacy-runtime.sh"
fi
vm shell rshim-dpf-management -- sudo bash /tmp/dpf-bootstrap-node.sh management 192.168.50.10 management
vm shell rshim-dpf-dpu-cp -- sudo bash /tmp/dpf-bootstrap-node.sh control-plane 192.168.50.11 dpu-control-plane
umask 077
join_file=$(mktemp)
trap 'rm -f -- "$join_file"' EXIT
vm shell rshim-dpf-management -- sudo kubeadm token create --print-join-command >"$join_file"
for n in 1 2; do
    vm shell "rshim-dpf-host-$n" -- sudo bash /tmp/dpf-bootstrap-node.sh host "192.168.50.$((30+n))" "worker$n"
    vm cp "$join_file" "rshim-dpf-host-$n:/tmp/dpf-join.sh"
    vm shell "rshim-dpf-host-$n" -- sudo bash -c 'if ! test -f /etc/kubernetes/kubelet.conf; then bash /tmp/dpf-join.sh; fi; rm -f /tmp/dpf-join.sh'
done
# HostAgent reads this label when its pod is first created. Setting it only
# inside the upstream suite is too late once configure has started discovery.
vm shell rshim-dpf-management -- sudo kubectl --kubeconfig=/etc/kubernetes/admin.conf label nodes worker1 worker2 \
    node-role.kubernetes.io/worker= \
    provisioning.dpu.nvidia.com/reboot-method=external \
    provisioning.dpu.nvidia.com/dpu-reboot-after-install= --overwrite
vm cp "$scripts/install-operator.sh" rshim-dpf-management:/tmp/dpf-install-operator.sh
vm cp "$fixture/install-discovery.sh" rshim-dpf-management:/tmp/dpf-install-discovery.sh
if [[ -n $previous_release ]]; then
    vm cp "$previous_release/v25.10.1.tar.gz" rshim-dpf-management:/tmp/rshim-dpf-previous.tar.gz
    vm cp "$fixture/install-baseline.sh" rshim-dpf-management:/tmp/rshim-install-baseline.sh
    vm cp "$fixture/stage-upgrade-sources.sh" rshim-dpf-management:/tmp/rshim-stage-upgrade-sources.sh
    vm shell rshim-dpf-management -- sudo bash /tmp/rshim-install-baseline.sh
else
    vm shell rshim-dpf-management -- sudo bash /tmp/dpf-install-operator.sh
    vm shell rshim-dpf-management -- sudo bash /tmp/dpf-install-discovery.sh
fi
vm cp "$repo/examples/dpf/test-configs/logging/loki-values.yaml" rshim-dpf-management:/tmp/rshim-loki-values.yaml
vm cp "$repo/examples/dpf/test-configs/logging/otel-values.yaml" rshim-dpf-management:/tmp/rshim-otel-values.yaml
vm cp "$fixture/install-monitoring.sh" rshim-dpf-management:/tmp/rshim-install-monitoring.sh
vm cp "$fixture/host-cni.py" rshim-dpf-management:/tmp/rshim-host-cni.py
vm shell rshim-dpf-management -- sudo bash /tmp/rshim-install-monitoring.sh
