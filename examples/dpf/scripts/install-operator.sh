#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
source /usr/share/dpf/versions.env
export KUBECONFIG=/etc/kubernetes/admin.conf
install -d /usr/share/dpf/source
cd /usr/share/dpf/source
if [[ ! -d doca-platform-${DPF_VERSION#v} ]]; then
  curl -fL --retry 3 "https://github.com/NVIDIA/doca-platform/archive/refs/tags/$DPF_VERSION.tar.gz" -o source.tar.gz
  tar -xzf source.tar.gz
fi
cd "doca-platform-${DPF_VERSION#v}"
helm repo add argoproj https://argoproj.github.io/argo-helm
helm repo add jetstack https://charts.jetstack.io
helm repo update
helm upgrade --install cert-manager jetstack/cert-manager --version "$CERT_MANAGER_VERSION" --namespace cert-manager --create-namespace --set crds.enabled=true --wait --timeout 10m
helm upgrade --install argo-cd argoproj/argo-cd --version "$ARGO_CD_VERSION" --namespace dpf-operator-system --create-namespace -f deploy/helmfiles/values/argo-cd.yaml --set repoServer.livenessProbe.timeoutSeconds=10 --set repoServer.readinessProbe.timeoutSeconds=10 --wait --timeout 10m
helm upgrade --install maintenance-operator oci://ghcr.io/mellanox/maintenance-operator-chart --version "$MAINTENANCE_OPERATOR_VERSION" --namespace dpf-operator-system -f deploy/helmfiles/values/maintenance-operator-chart.yaml --wait --timeout 10m
helm upgrade --install dpf-operator ./deploy/charts/dpf-operator --namespace dpf-operator-system --set controllerManager.image.repository=nvcr.io/nvidia/doca/dpf-system --set controllerManager.image.tag="$DPF_VERSION" --set enableNodeFeatureRules=false --set kamajiEtcdDefrag.enabled=false --wait --timeout 10m
