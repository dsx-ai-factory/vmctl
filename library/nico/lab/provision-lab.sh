#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

kubectl=/snap/microk8s/current/kubectl
kubeconfig=/var/snap/microk8s/current/credentials/client.config
assets=/usr/share/nico-local
keycloak_hostname=keycloak.nico-rest

KUBECTL_BIN=$kubectl \
KUBECONFIG=$kubeconfig \
PXE_ARTIFACT_IMAGE=localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts \
  "$assets/attach-nico.sh"

KUBECTL_BIN=$kubectl \
KUBECONFIG=$kubeconfig \
NICO_LOCAL_REGISTRY_ENDPOINT=localhost:32000 \
  "$assets/seed-credentials.sh"

keycloak_ip=$(
  "$kubectl" --kubeconfig "$kubeconfig" get service keycloak \
    -n nico-rest -o jsonpath='{.spec.clusterIP}'
)
rest_ip=$(
  "$kubectl" --kubeconfig "$kubeconfig" get service nico-rest-api \
    -n nico-rest -o jsonpath='{.spec.clusterIP}'
)
[[ -n "$keycloak_ip" && "$keycloak_ip" != None ]] || {
  echo "Keycloak service has no cluster IP" >&2
  exit 1
}
[[ -n "$rest_ip" && "$rest_ip" != None ]] || {
  echo "NICo REST service has no cluster IP" >&2
  exit 1
}

token=$(
  curl --fail --silent --show-error \
    --request POST \
    --header 'Content-Type: application/x-www-form-urlencoded' \
    --data 'grant_type=client_credentials&client_id=ncx-service&client_secret=nico-local-secret' \
    --resolve "$keycloak_hostname:8082:$keycloak_ip" \
    "http://$keycloak_hostname:8082/realms/nico/protocol/openid-connect/token" |
    jq -er '.access_token'
)
[[ -n "$token" ]] || {
  echo "Keycloak returned an empty NICo REST token" >&2
  exit 1
}

# The site agents initialize their Temporal subscription once. On a portable
# VM boot they can become ready before Temporal accepts connections, then stay
# ready without a workflow consumer. Wait for Temporal and replace the agents
# so Expected Machine workflows have a live subscriber before the REST API is
# used.
"$kubectl" --kubeconfig "$kubeconfig" rollout status \
  deployment/temporal-frontend -n temporal --timeout=15m
"$kubectl" --kubeconfig "$kubeconfig" rollout restart \
  statefulset/nico-rest-site-agent -n nico-rest >/dev/null
"$kubectl" --kubeconfig "$kubeconfig" rollout status \
  statefulset/nico-rest-site-agent -n nico-rest --timeout=15m

# The REST API initializes its accepted JWT issuers from Keycloak's JWKS. On a
# portable VM boot, its pods can become ready before Keycloak is listening and
# permanently skip that issuer. A successfully minted token is our Keycloak
# readiness boundary; replace the REST pods after it so they initialize with
# the live issuer before the token is used.
"$kubectl" --kubeconfig "$kubeconfig" rollout restart \
  deployment/nico-rest-api -n nico-rest >/dev/null
"$kubectl" --kubeconfig "$kubeconfig" rollout status \
  deployment/nico-rest-api -n nico-rest --timeout=15m

# Kubernetes can complete the rollout before the service proxy has published
# the replacement endpoints. Cross the same authenticated service boundary
# that the example uses before issuing its first one-shot REST request.
printf '%s' "$token" |
  "$assets/wait-rest-api.sh" \
    "http://$rest_ip:8388/v2/org/ncx/nico/site?pageSize=1"

printf '%s' "$token" |
  NICO_LOCAL_DPU_NUMBERS="${NICO_LOCAL_DPU_NUMBERS:-1}" \
  NICO_REST_TOKEN_FILE=- \
  NICO_REST_URL="http://$rest_ip:8388/v2/org/ncx/nico" \
    "$assets/provision.sh"

printf 'NICo-local cluster attachments, credentials, and expected machines are ready.\n'
