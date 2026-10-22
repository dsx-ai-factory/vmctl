#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
source /usr/share/dpf/versions.env
export KUBECONFIG=/etc/kubernetes/admin.conf
cd "/usr/share/dpf/source/doca-platform-${DPF_VERSION#v}"
helm repo add prometheus-community https://prometheus-community.github.io/helm-charts
helm repo add open-telemetry https://open-telemetry.github.io/opentelemetry-helm-charts
helm repo add grafana https://grafana.github.io/helm-charts
helm repo update prometheus-community open-telemetry grafana
helm upgrade --install kube-state-metrics prometheus-community/kube-state-metrics \
    --version 5.25.1 --namespace dpf-operator-system \
    -f deploy/helmfiles/values/kube-state-metrics.yaml \
    --set prometheus.monitor.enabled=false --wait --timeout 10m
helm upgrade --install loki grafana/loki --version 6.53.0 --namespace dpf-operator-system \
    -f deploy/helmfiles/values/loki.yaml -f /tmp/rshim-loki-values.yaml --wait --timeout 10m
helm upgrade --install opentelemetry-collector open-telemetry/opentelemetry-collector \
    --version 0.146.0 --namespace dpf-operator-system \
    -f deploy/helmfiles/values/opentelemetry-collector.yaml -f /tmp/rshim-otel-values.yaml \
    --wait --timeout 10m
kubectl apply -f test/objects/crd/multus/networkattachmentdefinition.yaml
kubectl wait --for=condition=Established crd/network-attachment-definitions.k8s.cni.cncf.io --timeout=60s
kubectl label crd network-attachment-definitions.k8s.cni.cncf.io app.kubernetes.io/managed-by=Helm --overwrite
kubectl annotate crd network-attachment-definitions.k8s.cni.cncf.io \
    meta.helm.sh/release-name=host-multus meta.helm.sh/release-namespace=kube-system --overwrite
python3 /tmp/rshim-host-cni.py /etc/cni/net.d/10-flannel.conflist >/tmp/rshim-host-multus.json
helm upgrade --install host-multus ./deploy/charts/dpu-networking/charts/multus \
    --namespace kube-system --set-json global.serviceDaemonSet={} \
    -f /tmp/rshim-host-multus.json --wait --timeout 10m
