#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
source /usr/share/dpf/versions.env
export KUBECONFIG=/etc/kubernetes/admin.conf
cd "/usr/share/dpf/source/doca-platform-${DPF_VERSION#v}"
# Use upstream discovery of the actual PCI functions, not hand-written DPU
# readiness or inventory labels.
helm repo add node-feature-discovery https://kubernetes-sigs.github.io/node-feature-discovery/charts
helm repo update node-feature-discovery
helm upgrade --install node-feature-discovery node-feature-discovery/node-feature-discovery \
    --version 0.18.3 --namespace dpf-operator-system \
    -f deploy/helmfiles/values/node-feature-discovery.yaml --wait --timeout 10m
helm upgrade dpf-operator ./deploy/charts/dpf-operator --namespace dpf-operator-system \
    --reuse-values --set enableNodeFeatureRules=true --wait --timeout 10m
kubectl get nodes -o wide
