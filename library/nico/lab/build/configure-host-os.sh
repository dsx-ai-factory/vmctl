#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

metadata_dir=${NICO_LOCAL_HOST_IMAGE_METADATA_DIR:-/usr/share/nico-local/install-images/host}
[[ -d "$metadata_dir" ]] || exit 0
kubectl=${NICO_LOCAL_KUBECTL_BIN:-/snap/microk8s/current/kubectl}
kubeconfig=${NICO_LOCAL_KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
os_name=${NICO_LOCAL_HOST_OS_NAME:-nico-local-ubuntu}
image_origin=${NICO_LOCAL_HOST_IMAGE_ORIGIN:-http://192.168.51.201:8080/public/blobs/internal/host-image}
site_name=${NICO_LOCAL_SITE_NAME:-nico-local-dns-lab}
site_wait=${NICO_LOCAL_SITE_WAIT_SECONDS:-300}
[[ "$site_wait" =~ ^[0-9]+$ ]] || {
  echo 'NICo site wait must be a non-negative number of seconds' >&2
  exit 2
}
site_ip_block_name=${NICO_LOCAL_SITE_IP_BLOCK_NAME:-nico-local-site-network}
site_ip_prefix=${NICO_LOCAL_SITE_IP_PREFIX:-10.123.0.0}
site_ip_prefix_length=${NICO_LOCAL_SITE_IP_PREFIX_LENGTH:-24}
tenant_prefix_length=${NICO_LOCAL_VPC_PREFIX_LENGTH:-29}
allocation_name=${NICO_LOCAL_ALLOCATION_NAME:-nico-local-network-allocation}

top_hash=$(<"$metadata_dir/top-hash")
top_digest=${top_hash#sha256:}
image_sha=$(<"$metadata_dir/layer-sha256")
for digest in "$top_digest" "$image_sha"; do
  [[ "$digest" =~ ^[0-9a-f]{64}$ ]] || {
    echo "NICo-local host install metadata contains an invalid digest" >&2
    exit 1
  }
done
image_url="$image_origin/layers/$top_digest/disk.qcow2"

kube() { "$kubectl" --kubeconfig "$kubeconfig" "$@"; }
keycloak_ip=$(kube get service keycloak -n nico-rest -o jsonpath='{.spec.clusterIP}')
rest_ip=$(kube get service nico-rest-api -n nico-rest -o jsonpath='{.spec.clusterIP}')
[[ -n "$keycloak_ip" && "$keycloak_ip" != None && -n "$rest_ip" && "$rest_ip" != None ]] || {
  echo "NICo-local cannot resolve its REST or identity service" >&2
  exit 1
}
authenticate() {
  local token_response lifetime
  if token_response=$(curl --fail-with-body --silent --show-error --max-time 30 --request POST \
      --header 'Content-Type: application/x-www-form-urlencoded' \
      --data 'grant_type=client_credentials&client_id=ncx-service&client_secret=nico-local-secret' \
      --resolve "keycloak.nico-rest:8082:$keycloak_ip" \
      http://keycloak.nico-rest:8082/realms/nico/protocol/openid-connect/token); then
    token=$(jq -er '.access_token' <<<"$token_response") || return
    lifetime=$(jq -er '.expires_in // 60 | select(type == "number" and . >= 1) | floor' \
      <<<"$token_response") || return
    token_refresh_at=$((SECONDS + (lifetime > 10 ? lifetime - 10 : 0)))
  else
    [[ -z "$token_response" ]] || printf '%s\n' "$token_response" >&2
    return 1
  fi
}
authenticate
rest_api="http://$rest_ip:8388/v2/org/ncx/nico"
rest() {
  # Registration can take longer than the service account token's lifetime.
  # Renew before expiry; authorization failures still stop the operation.
  if (( SECONDS >= token_refresh_at )); then authenticate || return; fi
  method=$1
  path=$2
  payload=${3:-}
  arguments=(--config - --fail-with-body --silent --show-error --max-time 30 --request "$method")
  if [[ -n "$payload" ]]; then
    arguments+=(--header 'Content-Type: application/json' --data "$payload")
  fi
  local request_status retry_deadline=$((SECONDS + site_wait))
  while :; do
    if response=$(printf 'header = "Authorization: Bearer %s"\n' "$token" |
        curl "${arguments[@]}" "$rest_api$path"); then
      printf '%s\n' "$response"
      return 0
    else
      request_status=$?
    fi
    # The pinned REST handler rolls back Image OS creation when its synchronous
    # site workflow fails. Retry only a refused Core connection: that RPC never
    # reached Core. Do not replay timeouts or ambiguous mutation failures.
    if [[ "$method" = POST && "$path" = /operating-system && "$request_status" = 22 ]] &&
       (( SECONDS < retry_deadline )) &&
       jq -e '.source == "nico" and (.message | type == "string") and
         (.message | startswith("Failed to execute sync workflow to create Operating System on Site: rpc error: code = Unavailable desc = connection error:")) and
         (.message | contains("connect: connection refused"))' \
         <<<"$response" >/dev/null 2>&1; then
      echo 'warning: NICo Core connection refused during OS registration; retrying in 2s' >&2
      sleep 2
      if (( SECONDS >= token_refresh_at )); then authenticate || return; fi
      continue
    fi
    printf 'NICo REST %s %s failed\n' "$method" "$path" >&2
    [[ -z "$response" ]] || printf '%s\n' "$response" >&2
    return 1
  done
}

service_account=$(rest GET /service-account/current)
jq -e '.enabled == true' <<<"$service_account" >/dev/null || {
  echo "NICo REST service-account mode is not enabled" >&2
  exit 1
}
# API readiness can precede the REST site's registration update after a
# restart. Keep all mutations behind this bounded registration check.
deadline=$((SECONDS + site_wait))
while :; do
  sites=$(rest GET '/site?pageSize=100')
  site=$(jq -ec --arg name "$site_name" \
    '[.[] | select(.name == $name)] | if length == 1 then .[0] else empty end' \
    <<<"$sites")
  site_id=$(jq -er '.id' <<<"$site")
  site_status=$(jq -er '.status // "Unknown"' <<<"$site")
  [[ "$site_status" != Registered ]] || break
  if (( SECONDS >= deadline )); then
    echo 'NICo site did not become registered' >&2
    printf '  site: %s\n  observed status: %s\n  wait limit: %s seconds\n' \
      "$site_name" "$site_status" "$site_wait" >&2
    if ! python3 "${NICO_LOCAL_REGISTRATION_DIAGNOSTICS_COMMAND:-/usr/local/libexec/nico-local-record-registration-state}" \
        --site <<<"$site" >&2; then
      echo 'warning: could not record REST site status history; preserving registration failure' >&2
    fi
    exit 1
  fi
  sleep 2
done
# Registered is persisted state, not proof that the live agent can reach Core.
# Wait for its dependency checks before issuing synchronous REST mutations.
kube rollout status statefulset/nico-rest-site-agent -n nico-rest \
  --timeout=300s >/dev/null
if ! jq -e '.capabilities.imageBasedOperatingSystem == true' <<<"$site" >/dev/null; then
  site=$(rest PATCH "/site/$site_id" \
    '{"capabilities":{"imageBasedOperatingSystem":true}}')
  jq -e '.capabilities.imageBasedOperatingSystem == true' <<<"$site" >/dev/null || {
    echo "NICo site $site_name did not enable image-based operating systems" >&2
    exit 1
  }
fi

tenant=$(rest GET /tenant/current)
tenant_id=$(jq -er '.id' <<<"$tenant")

# NICo intentionally creates the Tenant/Site association through a real
# provider Allocation. Establish that relationship before creating the
# tenant-owned image OS; the same provider block and child allocation are
# reused by the launch-time VPC workflow.
ip_blocks=$(rest GET "/ipblock?siteId=$site_id&includeUsageStats=true&pageSize=100")
site_ip_block=$(jq -ec \
  --arg name "$site_ip_block_name" \
  --arg prefix "$site_ip_prefix" \
  --argjson length "$site_ip_prefix_length" '
  [.[] |
    select(.tenantId == null) |
    select(.name == $name or (.prefix == $prefix and .prefixLength == $length))] |
  if length == 1 then .[0] else empty end
' <<<"$ip_blocks" || true)
if [[ -n "$site_ip_block" ]]; then
  site_ip_block_id=$(jq -er '.id' <<<"$site_ip_block")
  jq -e \
    --arg prefix "$site_ip_prefix" \
    --argjson length "$site_ip_prefix_length" \
    '.prefix == $prefix and .prefixLength == $length' \
    <<<"$site_ip_block" >/dev/null || {
      echo "existing NICo-local Site IP block does not match $site_ip_prefix/$site_ip_prefix_length" >&2
      exit 1
    }
else
  payload=$(jq -nc \
    --arg name "$site_ip_block_name" \
    --arg site "$site_id" \
    --arg prefix "$site_ip_prefix" \
    --argjson length "$site_ip_prefix_length" '
    {
      name:$name,
      description:"Provider block for the vmctl NICo host-link network",
      siteId:$site,
      routingType:"DatacenterOnly",
      prefix:$prefix,
      prefixLength:$length,
      protocolVersion:"IPv4"
    }
  ')
  site_ip_block=$(rest POST /ipblock "$payload")
  site_ip_block_id=$(jq -er '.id' <<<"$site_ip_block")
fi

allocations=$(rest GET "/allocation?siteId=$site_id&tenantId=$tenant_id&resourceType=IPBlock&pageSize=100")
allocation=$(jq -ec \
  --arg name "$allocation_name" \
  --arg block "$site_ip_block_id" '
  [.[] |
    select(.name == $name or
      (.allocationConstraints | any(
        .resourceType == "IPBlock" and .resourceTypeId == $block)))] |
  if length == 1 then .[0] else empty end
' <<<"$allocations" || true)
if [[ -n "$allocation" ]]; then
  jq -e \
    --arg block "$site_ip_block_id" \
    --argjson length "$tenant_prefix_length" '
    .allocationConstraints[0].resourceType == "IPBlock" and
    .allocationConstraints[0].resourceTypeId == $block and
    .allocationConstraints[0].constraintType == "OnDemand" and
    .allocationConstraints[0].constraintValue == $length
  ' <<<"$allocation" >/dev/null || {
    echo "existing NICo-local network Allocation does not match the Site IP block" >&2
    exit 1
  }
else
  payload=$(jq -nc \
    --arg name "$allocation_name" \
    --arg tenant "$tenant_id" \
    --arg site "$site_id" \
    --arg block "$site_ip_block_id" \
    --argjson length "$tenant_prefix_length" '
    {
      name:$name,
      description:"Tenant network allocation for the vmctl NICo lab",
      tenantId:$tenant,
      siteId:$site,
      allocationConstraints:[{
        resourceType:"IPBlock",
        resourceTypeId:$block,
        constraintType:"OnDemand",
        constraintValue:$length
      }]
    }
  ')
  rest POST /allocation "$payload" >/dev/null
fi

operating_systems=$(rest GET '/operating-system?pageSize=100')
existing=$(jq -ec --arg name "$os_name" '[.[] | select(.name == $name)] | if length == 1 then .[0] else empty end' <<<"$operating_systems" || true)
if [[ -n "$existing" ]]; then
  jq -e --arg url "$image_url" --arg sha "$image_sha" --arg site "$site_id" --arg tenant "$tenant_id" '
    .type == "Image" and .tenantId == $tenant and
    .imageUrl == $url and .imageSha == $sha and .imageDisk == "/dev/sda" and
    .rootFsLabel == "cloudimg-rootfs" and .isCloudInit == true and
    ((.siteIds == [$site]) or ([.siteAssociations[]?.site.id] | index($site) != null))
  ' <<<"$existing" >/dev/null || {
    echo "existing NICo-local operating system does not match the built install image" >&2
    exit 1
  }
  exit 0
fi

user_data=$'#cloud-config\n{}\n'
payload=$(jq -nc \
  --arg name "$os_name" --arg site "$site_id" \
  --arg url "$image_url" --arg sha "$image_sha" --arg user_data "$user_data" '
  {
    name:$name,
    description:"Ubuntu host image installed through NICo PXE",
    siteIds:[$site],
    imageUrl:$url,
    imageSha:$sha,
    # NICo accepts physical-machine sd/nvme device names for imageDisk. The
    # example firmware shim independently maps that contract onto the lab
    # target virtio /dev/vda disk.
    imageDisk:"/dev/sda",
    rootFsLabel:"cloudimg-rootfs",
    phoneHomeEnabled:false,
    userData:$user_data,
    allowOverride:true
  }')
rest POST /operating-system "$payload" >/dev/null
echo "configured NICo operating system $os_name from the static host install image"
