#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
configure_host_os=$repo_root/library/nico/lab/configure-host-os.sh

fixture=$(mktemp -d "${TMPDIR:-/tmp}/nico-local-host-os-config.XXXXXX")
case "$fixture" in
  "${TMPDIR:-/tmp}"/nico-local-host-os-config.*) ;;
  *) echo "refusing unsafe host-OS test fixture: $fixture" >&2; exit 1 ;;
esac
trap 'rm -rf -- "$fixture"' EXIT
mkdir -p "$fixture/bin" "$fixture/metadata" "$fixture/state"
printf 'sha256:%064d\n' 0 >"$fixture/metadata/top-hash"
printf '%064d\n' 1 >"$fixture/metadata/layer-sha256"

cat >"$fixture/bin/kubectl" <<'SCRIPT'
#!/bin/sh
set -eu
case "$*" in
  *'get service keycloak '*) printf '10.0.0.2' ;;
  *'get service nico-rest-api '*) printf '10.0.0.3' ;;
  *) echo "unexpected kubectl invocation: $*" >&2; exit 2 ;;
esac
SCRIPT
chmod 0755 "$fixture/bin/kubectl"

cat >"$fixture/bin/curl" <<'SCRIPT'
#!/bin/sh
set -eu

method=GET
body=
url=
while [ "$#" -gt 0 ]; do
  case "$1" in
    --config)
      [ "$2" = - ]
      cat >/dev/null
      shift 2
      ;;
    --request)
      method=$2
      shift 2
      ;;
    --data)
      body=$2
      shift 2
      ;;
    --header|--resolve)
      shift 2
      ;;
    --fail-with-body|--silent|--show-error)
      shift
      ;;
    http://*|https://*)
      url=$1
      shift
      ;;
    *)
      echo "unexpected curl argument: $1" >&2
      exit 2
      ;;
  esac
done
[ -n "$url" ]

site_id=11111111-1111-1111-1111-111111111111
tenant_id=22222222-2222-2222-2222-222222222222
block_id=33333333-3333-3333-3333-333333333333
allocation_id=44444444-4444-4444-4444-444444444444

case "$method $url" in
  "POST "*'/realms/nico/protocol/openid-connect/token')
    printf '{"access_token":"test-token"}\n'
    ;;
  "GET "*'/service-account/current')
    if [ "${REST_FAIL_SERVICE_ACCOUNT:-false}" = true ]; then
      printf '{"message":"test authorization failure"}\n'
      exit 22
    fi
    printf '{"enabled":true}\n'
    ;;
  "GET "*'/site?pageSize=100')
    capability=false
    [ ! -f "$REST_STATE_DIR/site-capability" ] || capability=true
    jq -nc --arg site "$site_id" --argjson capability "$capability" \
      '[{name:"nico-local-dns-lab",id:$site,status:"Registered",capabilities:{imageBasedOperatingSystem:$capability}}]'
    ;;
  "PATCH "*"/site/$site_id")
    printf '%s\n' "PATCH site" >>"$REST_STATE_DIR/mutations"
    jq -e '.capabilities.imageBasedOperatingSystem == true' <<EOF >/dev/null
$body
EOF
    : >"$REST_STATE_DIR/site-capability"
    jq -nc --arg site "$site_id" \
      '{name:"nico-local-dns-lab",id:$site,status:"Registered",capabilities:{imageBasedOperatingSystem:true}}'
    ;;
  "GET "*'/tenant/current')
    jq -nc --arg tenant "$tenant_id" '{id:$tenant}'
    ;;
  "GET "*'/ipblock?'*)
    if [ -f "$REST_STATE_DIR/ipblock" ]; then
      jq -nc --arg block "$block_id" --arg site "$site_id" \
        '[{id:$block,name:"nico-local-site-network",tenantId:null,siteId:$site,prefix:"10.123.0.0",prefixLength:24}]'
    else
      printf '[]\n'
    fi
    ;;
  "POST "*'/ipblock')
    printf '%s\n' "POST ipblock" >>"$REST_STATE_DIR/mutations"
    jq -e --arg site "$site_id" '
      .name == "nico-local-site-network" and .siteId == $site and
      .prefix == "10.123.0.0" and .prefixLength == 24 and
      .routingType == "DatacenterOnly" and .protocolVersion == "IPv4"
    ' <<EOF >/dev/null
$body
EOF
    : >"$REST_STATE_DIR/ipblock"
    jq -nc --arg block "$block_id" --arg site "$site_id" \
      '{id:$block,name:"nico-local-site-network",tenantId:null,siteId:$site,prefix:"10.123.0.0",prefixLength:24}'
    ;;
  "GET "*'/allocation?'*)
    if [ -f "$REST_STATE_DIR/allocation" ]; then
      jq -nc --arg allocation "$allocation_id" --arg tenant "$tenant_id" \
        --arg site "$site_id" --arg block "$block_id" '
        [{id:$allocation,name:"nico-local-network-allocation",tenantId:$tenant,siteId:$site,
          allocationConstraints:[{resourceType:"IPBlock",resourceTypeId:$block,
            constraintType:"OnDemand",constraintValue:29,
            derivedResourceId:"55555555-5555-5555-5555-555555555555"}]}]
      '
    else
      printf '[]\n'
    fi
    ;;
  "POST "*'/allocation')
    printf '%s\n' "POST allocation" >>"$REST_STATE_DIR/mutations"
    [ -f "$REST_STATE_DIR/ipblock" ]
    jq -e --arg tenant "$tenant_id" --arg site "$site_id" --arg block "$block_id" '
      .name == "nico-local-network-allocation" and
      .tenantId == $tenant and .siteId == $site and
      .allocationConstraints == [{resourceType:"IPBlock",resourceTypeId:$block,
        constraintType:"OnDemand",constraintValue:29}]
    ' <<EOF >/dev/null
$body
EOF
    : >"$REST_STATE_DIR/allocation"
    jq -nc --arg allocation "$allocation_id" '{id:$allocation}'
    ;;
  "GET "*'/operating-system?pageSize=100')
    if [ -f "$REST_STATE_DIR/operating-system-request" ]; then
      jq -c --arg tenant "$tenant_id" --arg site "$site_id" '
        . + {id:"66666666-6666-6666-6666-666666666666",type:"Image",tenantId:$tenant,
          isCloudInit:(.userData != null and .userData != ""),siteAssociations:[{site:{id:$site}}]}
      ' "$REST_STATE_DIR/operating-system-request" | jq -s '.'
    else
      printf '[]\n'
    fi
    ;;
  "POST "*'/operating-system')
    printf '%s\n' "POST operating-system" >>"$REST_STATE_DIR/mutations"
    if [ ! -f "$REST_STATE_DIR/site-capability" ] ||
       [ ! -f "$REST_STATE_DIR/allocation" ]; then
      printf '{"message":"site prerequisites are missing"}\n'
      exit 22
    fi
    jq -e --arg site "$site_id" '
      .name == "nico-local-ubuntu" and .siteIds == [$site] and
      .imageUrl == "http://192.168.49.201:8080/public/blobs/internal/host-image/layers/0000000000000000000000000000000000000000000000000000000000000000/disk.qcow2" and
      .imageSha == "0000000000000000000000000000000000000000000000000000000000000001" and
      .imageDisk == "/dev/sda" and .rootFsLabel == "cloudimg-rootfs" and
      .phoneHomeEnabled == false and .allowOverride == true and
      .userData == "#cloud-config\n{}\n" and
      (has("tenantId") | not) and (has("isCloudInit") | not)
    ' <<EOF >/dev/null
$body
EOF
    printf '%s\n' "$body" >"$REST_STATE_DIR/operating-system-request"
    jq -nc '{id:"66666666-6666-6666-6666-666666666666"}'
    ;;
  *)
    echo "unexpected request: $method $url" >&2
    exit 2
    ;;
esac
SCRIPT
chmod 0755 "$fixture/bin/curl"

run_configure() {
  PATH="$fixture/bin:$PATH" \
  REST_STATE_DIR="$fixture/state" \
  NICO_LOCAL_HOST_IMAGE_METADATA_DIR="$fixture/metadata" \
  NICO_LOCAL_KUBECTL_BIN="$fixture/bin/kubectl" \
  NICO_LOCAL_KUBECONFIG="$fixture/kubeconfig" \
    "$configure_host_os"
}

first_output=$(run_configure)
test "$first_output" = \
  'configured NICo operating system nico-local-ubuntu from the static host install image'
test "$(grep -c '^PATCH site$' "$fixture/state/mutations")" -eq 1
test "$(grep -c '^POST ipblock$' "$fixture/state/mutations")" -eq 1
test "$(grep -c '^POST allocation$' "$fixture/state/mutations")" -eq 1
test "$(grep -c '^POST operating-system$' "$fixture/state/mutations")" -eq 1

second_output=$(run_configure)
test -z "$second_output"
test "$(wc -l <"$fixture/state/mutations")" -eq 4

if failure_output=$(REST_FAIL_SERVICE_ACCOUNT=true run_configure 2>&1); then
  echo 'host-OS setup ignored a REST authorization failure' >&2
  exit 1
fi
test "$failure_output" = $'NICo REST GET /service-account/current failed\n{"message":"test authorization failure"}'

printf 'NICo host OS setup uses the real Site capability and Allocation prerequisites idempotently.\n'
