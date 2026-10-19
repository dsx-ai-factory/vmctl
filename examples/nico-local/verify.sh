#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
KUBECTL_BIN=${KUBECTL_BIN:-/snap/microk8s/current/kubectl}
KUBECONFIG=${KUBECONFIG:-$HOME/.kube/config}

kube() {
  timeout --kill-after=5s 130s "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" --request-timeout=120s "$@"
}

# Verify live service readiness. Installation and host traffic are exercised
# by the provisioning and tenant checks, not inferred from configuration text.
kube wait --for=condition=Ready nodes --all --timeout=120s
for deployment in nico-pxe nico-dhcp nico-bmc-proxy nico-api nico-local-dhcp-relay; do
  kube rollout status deployment/"$deployment" -n nico-system --timeout=120s
done
kube rollout status deployment/nico-rest-api -n nico-rest --timeout=120s

echo "Control-plane nodes and provisioning services are ready"
