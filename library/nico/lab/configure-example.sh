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
curl_args="--connect-timeout 5 --max-time 30"
dpu_numbers=${NICO_LOCAL_DPU_NUMBERS:-1}
selected_numbers=
for number in $dpu_numbers; do
  case "$number" in
    1|2|3) ;;
    *)
      echo "NICO_LOCAL_DPU_NUMBERS accepts only space-separated DPU numbers 1, 2, and 3" >&2
      exit 2
      ;;
  esac
  case " $selected_numbers " in
    *" $number "*)
      echo "NICO_LOCAL_DPU_NUMBERS must not contain duplicate DPU number $number" >&2
      exit 2
      ;;
  esac
  selected_numbers="${selected_numbers:+$selected_numbers }$number"
done
[ -n "$selected_numbers" ] || {
  echo "NICO_LOCAL_DPU_NUMBERS must select at least one DPU number" >&2
  exit 2
}

api() {
  method=$1
  path=$2
  body=${3:-}
  allow_conflict=${4:-false}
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
  if [ "$status" -lt 200 ] 2>/dev/null || [ "$status" -ge 300 ] 2>/dev/null; then
    echo "NICo REST $method $path returned HTTP $status" >&2
    cat "$response" >&2
    rm -f "$response"
    return 1
  fi
  cat "$response"
  rm -f "$response"
}

sites=$(api GET '/site?pageSize=100')
site_id=$(printf '%s' "$sites" | jq -er --arg name "$site_name" '.[] | select(.name == $name) | .id' | head -n1)

expected=$(api GET "/expected-machine?siteId=$site_id&pageSize=100")
for number in $selected_numbers; do
  host_bmc_mac=$(printf '02:00:00:%02d:00:04' "$number")
  if printf '%s' "$expected" | jq -e --arg mac "$host_bmc_mac" 'any(.[]; (.bmcMacAddress | ascii_downcase) == ($mac | ascii_downcase))' >/dev/null; then
    continue
  fi
  chassis_serial=$(printf '020000%02d0004' "$number")
  dpu_serial=$(printf 'MT020000%02d0003' "$number")
  request=$(jq -nc --arg site "$site_id" --arg mac "$host_bmc_mac" \
    --arg chassis "$chassis_serial" --arg dpu "$dpu_serial" --arg name "nico-local-host-$number" \
    '{siteId:$site,bmcMacAddress:$mac,defaultBmcUsername:"root",defaultBmcPassword:"factory_password",chassisSerialNumber:$chassis,fallbackDPUSerialNumbers:[$dpu],name:$name,description:"vm NICo local Multus lab",isDpfEnabled:false,hostLifecycleProfile:{disableLockdown:true}}')
  api POST /expected-machine "$request" >/dev/null
done

echo "registered Expected Machines $selected_numbers for site $site_name ($site_id)"
