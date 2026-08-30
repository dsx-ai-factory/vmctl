#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -eq 1 ]] || {
  printf 'usage: %s REST_API_URL\n' "$0" >&2
  exit 2
}

readonly rest_api_url=$1
readonly attempts=${NICO_LOCAL_REST_WAIT_ATTEMPTS:-30}
readonly retry_delay=${NICO_LOCAL_REST_RETRY_DELAY_SECONDS:-2}

case "$attempts:$retry_delay" in
  *[!0-9:]*|0:*|*:)
    printf 'NICo REST wait settings must be non-negative integers with at least one attempt\n' >&2
    exit 2
    ;;
esac

token=$(cat)
readonly token
[[ -n "$token" ]] || {
  printf 'NICo REST readiness token is empty\n' >&2
  exit 2
}

for ((attempt = 1; attempt <= attempts; attempt++)); do
  status=000
  if response_status=$(curl --connect-timeout 2 --max-time 5 \
      --silent --output /dev/null --write-out '%{http_code}' \
      --header "Authorization: Bearer $token" "$rest_api_url"); then
    status=$response_status
  fi

  case "$status" in
    2??)
      exit 0
      ;;
    000|408|425|429|5??)
      ;;
    *)
      printf 'NICo REST readiness returned non-retryable HTTP %s\n' "$status" >&2
      exit 1
      ;;
  esac

  if [[ "$attempt" -eq "$attempts" ]]; then
    printf 'NICo REST did not become reachable after %d attempts: %s\n' \
      "$attempt" "$rest_api_url" >&2
    exit 1
  fi
  printf 'warning: NICo REST is not reachable (attempt %d/%d, HTTP %s); retrying\n' \
    "$attempt" "$attempts" "$status" >&2
  sleep "$retry_delay"
done
