#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)

test -c /dev/kvm
test -c /dev/vhost-vsock
grep -Eq '(vmx|svm)' /proc/cpuinfo

sudo apt-get update
sudo apt-get install -y --no-install-recommends docker.io snapd
sudo systemctl enable --now docker snapd.socket

if ! command -v microk8s >/dev/null 2>&1; then
  sudo snap install microk8s --classic \
    --channel="${MICROK8S_CHANNEL:-latest/stable}"
fi
sudo microk8s status --wait-ready
sudo microk8s enable dns
sudo microk8s enable hostpath-storage
sudo microk8s enable community
sudo microk8s enable multus
sudo microk8s status --wait-ready
sudo microk8s kubectl wait \
  --for=condition=Established \
  customresourcedefinition/network-attachment-definitions.k8s.cni.cncf.io \
  --timeout=5m

"$example_dir/setup-node.sh"
"$example_dir/build-image.sh"
KUBE_SUDO=1 "$example_dir/up.sh"
KUBE_SUDO=1 "$example_dir/verify.sh"

old_pod=$(sudo microk8s kubectl get pods -n vm-system -l app=vmctl \
  -o jsonpath='{.items[0].metadata.name}')
sudo microk8s kubectl delete pod "$old_pod" -n vm-system --wait
sudo microk8s kubectl rollout status deployment/vmctl -n vm-system --timeout=15m
new_pod=$(sudo microk8s kubectl get pods -n vm-system -l app=vmctl \
  -o jsonpath='{.items[0].metadata.name}')
[[ -n "$new_pod" && "$new_pod" != "$old_pod" ]]
restart_count=$(sudo microk8s kubectl get pod "$new_pod" -n vm-system \
  -o jsonpath='{.status.containerStatuses[0].restartCount}')
[[ "$restart_count" == 0 ]]
KUBE_SUDO=1 "$example_dir/verify.sh"

printf 'the runtime pod reconciled its stack and both managed links after replacement\n'
