#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

kubectl=${KUBECTL_BIN:-/snap/microk8s/current/kubectl}
kubeconfig=${KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
curl_bin=${CURL_BIN:-curl}
probe_attempts=${NICO_LOCAL_PUBLISHED_SERVICE_ATTEMPTS:-60}
probe_interval=${NICO_LOCAL_PUBLISHED_SERVICE_INTERVAL:-2}

kube() {
  "$kubectl" --kubeconfig "$kubeconfig" "$@"
}

check_node_ports() {
  namespace=$1
  shift
  actual=$(kube get services -n "$namespace" \
    -o jsonpath='{range .items[*]}{range .spec.ports[*]}{.nodePort}{"\n"}{end}{end}')
  for expected in "$@"; do
    if ! printf '%s\n' "$actual" | grep -Fxq "$expected"; then
      echo "$namespace has no service exposing NodePort $expected" >&2
      exit 1
    fi
  done
}

probe_http() {
  name=$1
  url=$2
  policy=${3:-success}
  attempt=1
  while [ "$attempt" -le "$probe_attempts" ]; do
    if status=$("$curl_bin" --insecure --silent --show-error --output /dev/null \
      --write-out '%{http_code}' --connect-timeout 2 --max-time 5 "$url" 2>/dev/null); then
      case "$policy:$status" in
        success:2??|authenticated:2??|authenticated:3??|authenticated:401|authenticated:403) return 0 ;;
      esac
      failure="$name returned HTTP $status through its guest NodePort"
    else
      failure="$name is not reachable through its guest NodePort"
    fi
    if [ "$attempt" -lt "$probe_attempts" ]; then
      sleep "$probe_interval"
    fi
    attempt=$((attempt + 1))
  done
  echo "$failure after $probe_attempts attempts" >&2
  exit 1
}

kube rollout status deployment/keycloak -n nico-rest --timeout=10s >/dev/null
check_node_ports nico-system 30084
check_node_ports nico-rest 30083 30082
check_node_ports temporal 30080

probe_http "NICo Core UI" https://127.0.0.1:30084/admin/ authenticated
probe_http "NICo REST API" http://127.0.0.1:30083/v2/org/ncx/nico/site?pageSize=1 authenticated
probe_http "Keycloak" http://127.0.0.1:30082/realms/nico/.well-known/openid-configuration
probe_http "Temporal UI" http://127.0.0.1:30080/

echo "NICo-local published services are ready"
