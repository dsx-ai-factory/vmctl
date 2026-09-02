#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

kubectl=${KUBECTL_BIN:-/snap/microk8s/current/kubectl}
kubeconfig=${KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
curl_bin=${CURL_BIN:-curl}

kube() {
  "$kubectl" --kubeconfig "$kubeconfig" "$@"
}

check_node_port() {
  namespace=$1
  service=$2
  expected=$3
  actual=$(kube get service "$service" -n "$namespace" \
    -o jsonpath='{.spec.ports[0].nodePort}')
  [ "$actual" = "$expected" ] || {
    echo "$namespace/$service exposes NodePort $actual, expected $expected" >&2
    exit 1
  }
}

probe_http() {
  name=$1
  url=$2
  status=$("$curl_bin" --insecure --silent --show-error --output /dev/null \
    --write-out '%{http_code}' --connect-timeout 2 --max-time 5 "$url") || {
    echo "$name is not reachable through its guest NodePort" >&2
    exit 1
  }
  case "$status" in
    1??|2??|3??|4??) ;;
    *)
      echo "$name returned HTTP $status through its guest NodePort" >&2
      exit 1
      ;;
  esac
}

kube rollout status deployment/keycloak -n nico-rest --timeout=10s >/dev/null
check_node_port nico-system nico-local-nico-api-nodeport 30443
check_node_port nico-rest nico-rest-api 30388
check_node_port nico-rest keycloak-nodeport 30082
check_node_port nico-rest temporal-web 30233

probe_http "NICo Core UI" https://127.0.0.1:30443/admin/
probe_http "NICo REST API" http://127.0.0.1:30388/v2/org/ncx/nico/site?pageSize=1
probe_http "Keycloak" http://127.0.0.1:30082/realms/nico/.well-known/openid-configuration
probe_http "Temporal UI" http://127.0.0.1:30233/

echo "NICo-local published services are ready"
