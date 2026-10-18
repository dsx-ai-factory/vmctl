#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

: "${NICO_REST_TOKEN_FILE:?set NICO_REST_TOKEN_FILE to a mode-0600 token file, or - to read the token from stdin}"
if [ "$NICO_REST_TOKEN_FILE" = - ]; then
  token=$(cat)
else
  [ -f "$NICO_REST_TOKEN_FILE" ] || {
    echo "NICo REST token file does not exist: $NICO_REST_TOKEN_FILE" >&2
    exit 1
  }
  token=$(cat "$NICO_REST_TOKEN_FILE")
fi
[ -n "$token" ] || { echo "NICo REST token is empty" >&2; exit 1; }

api_root=${NICO_REST_URL:-http://127.0.0.1:18388/v2/org/ncx/nico}
site_name=${NICO_SITE_NAME:-nico-local-dns-lab}
use_dpf=${NICO_LOCAL_EXPECTED_MACHINE_DPF:-false}
machine_prefix=${NICO_LOCAL_EXPECTED_MACHINE_PREFIX:-nico-local}
machine_count=${NICO_LOCAL_EXPECTED_MACHINE_COUNT:-3}
api_attempts=${NICO_LOCAL_REST_API_ATTEMPTS:-12}
api_retry_seconds=${NICO_LOCAL_REST_API_RETRY_SECONDS:-5}
case "$use_dpf" in
  true|false) ;;
  *) echo "NICO_LOCAL_EXPECTED_MACHINE_DPF must be true or false" >&2; exit 2 ;;
esac
case "$machine_count" in
  [2-8]) ;;
  *) echo "NICO_LOCAL_EXPECTED_MACHINE_COUNT must be an integer from 2 through 8" >&2; exit 2 ;;
esac
case "$machine_prefix" in
  ''|*[!a-z0-9-]*|-*|*-)
    echo "NICO_LOCAL_EXPECTED_MACHINE_PREFIX must be a lowercase name prefix" >&2
    exit 2
    ;;
esac
case "$api_attempts" in
  ''|*[!0-9]*|0)
    echo "NICO_LOCAL_REST_API_ATTEMPTS must be a positive integer" >&2
    exit 2
    ;;
esac
case "$api_retry_seconds" in
  ''|*[!0-9]*)
    echo "NICO_LOCAL_REST_API_RETRY_SECONDS must be a non-negative integer" >&2
    exit 2
    ;;
esac
curl_args="--connect-timeout 5 --max-time 30"

api() {
  method=$1
  path=$2
  body=${3:-}
  allow_conflict=${4:-false}
  attempt=1
  while :; do
    response=$(mktemp)
    if [ -n "$body" ]; then
      status=$(curl $curl_args -sS -o "$response" -w '%{http_code}' -X "$method" \
        -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
        --data "$body" "$api_root$path") || status=000
    else
      status=$(curl $curl_args -sS -o "$response" -w '%{http_code}' -X "$method" \
        -H "Authorization: Bearer $token" "$api_root$path") || status=000
    fi
    if [ "$status" = 409 ] && [ "$allow_conflict" = true ]; then
      rm -f "$response"
      return 0
    fi
    case "$status" in
      2??)
        cat "$response"
        rm -f "$response"
        return 0
        ;;
      000|408|429|500|502|503|504)
        if [ "$attempt" -lt "$api_attempts" ]; then
          echo "warning: NICo REST $method $path returned HTTP $status (attempt $attempt/$api_attempts); retrying in ${api_retry_seconds}s" >&2
          rm -f "$response"
          sleep "$api_retry_seconds"
          attempt=$((attempt + 1))
          continue
        fi
        ;;
    esac
    echo "NICo REST $method $path returned HTTP $status" >&2
    cat "$response" >&2
    rm -f "$response"
    return 1
  done
}

sites=$(api GET '/site?pageSize=100')
site_id=$(printf '%s' "$sites" | jq -er --arg name "$site_name" '.[] | select(.name == $name) | .id' | head -n1)

expected=$(api GET "/expected-machine?siteId=$site_id&pageSize=100")
for number in $(seq 1 "$machine_count"); do
  host_bmc_mac=$(printf '02:00:00:%02d:00:04' "$number")
  if printf '%s' "$expected" | jq -e --arg mac "$host_bmc_mac" 'any(.[]; (.bmcMacAddress | ascii_downcase) == ($mac | ascii_downcase))' >/dev/null; then
    continue
  fi
  chassis_serial=$(printf '020000%02d0004' "$number")
  dpu_serial=$(printf 'MT020000%02d0003' "$number")
  machine_name=$machine_prefix-host-$number
  if [ "$use_dpf" = true ]; then
    request=$(jq -nc --arg site "$site_id" --arg mac "$host_bmc_mac" \
      --arg chassis "$chassis_serial" --arg dpu "$dpu_serial" --arg name "$machine_name" \
      '{siteId:$site,bmcMacAddress:$mac,defaultBmcUsername:"root",defaultBmcPassword:"factory_password",chassisSerialNumber:$chassis,fallbackDPUSerialNumbers:[$dpu],name:$name,description:"vm NICo local DPF lab",isDpfEnabled:true,hostLifecycleProfile:{disableLockdown:true}}')
  else
    request=$(jq -nc --arg site "$site_id" --arg mac "$host_bmc_mac" \
      --arg chassis "$chassis_serial" --arg dpu "$dpu_serial" --arg name "$machine_name" \
      '{siteId:$site,bmcMacAddress:$mac,defaultBmcUsername:"root",defaultBmcPassword:"factory_password",chassisSerialNumber:$chassis,fallbackDPUSerialNumbers:[$dpu],name:$name,description:"vm NICo local Multus lab",isDpfEnabled:false,hostLifecycleProfile:{disableLockdown:true}}')
  fi
  api POST /expected-machine "$request" >/dev/null
done

echo "registered $machine_count Expected Machines for site $site_name ($site_id)"
