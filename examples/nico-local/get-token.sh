#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
KUBECTL_BIN=${KUBECTL_BIN:-$example_dir/guest-kubectl.sh}
KUBECONFIG=${KUBECONFIG:-/dev/null}
machine=nico-local-nico
keycloak_hostname=keycloak.nico-rest

keycloak_ip=$(
  "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" get service keycloak \
    -n nico-rest -o jsonpath='{.spec.clusterIP}'
)
[[ -n "$keycloak_ip" && "$keycloak_ip" != None ]] || {
  printf 'Keycloak service has no cluster IP\n' >&2
  exit 1
}

response=$(
  "$VM_BIN" --state-dir "$STATE_DIR" shell "$machine" -- \
    curl \
    --fail --silent --show-error \
    --request POST \
    --header 'Content-Type: application/x-www-form-urlencoded' \
    --data 'grant_type=client_credentials&client_id=ncx-service&client_secret=nico-local-secret' \
    --resolve "$keycloak_hostname:8082:$keycloak_ip" \
    "http://$keycloak_hostname:8082/realms/nico/protocol/openid-connect/token"
)
printf '%s' "$response" |
  "$VM_BIN" --state-dir "$STATE_DIR" shell "$machine" -- jq -er '.access_token'
