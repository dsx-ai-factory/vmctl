#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

: "${NICO_REST_URL:?set NICO_REST_URL to the NICo REST API root}"
: "${NICO_REST_TOKEN_FILE:?set NICO_REST_TOKEN_FILE to a mode-0600 token file, or - to read the token from stdin}"

timeout=${NICO_REST_READY_TIMEOUT:-120}
interval=${NICO_REST_READY_INTERVAL:-2}
required_successes=${NICO_REST_READY_SUCCESSES:-3}
curl_bin=${CURL_BIN:-curl}

case "$timeout:$interval:$required_successes" in
  *[!0-9:]*|:*|*::*|*:)
    echo "NICo REST readiness timing values must be non-negative integers" >&2
    exit 2
    ;;
esac
[ "$timeout" -gt 0 ] && [ "$required_successes" -gt 0 ] || {
  echo "NICo REST readiness timeout and success count must be greater than zero" >&2
  exit 2
}

if [ "$NICO_REST_TOKEN_FILE" = - ]; then
  token=$(cat)
else
  [ -f "$NICO_REST_TOKEN_FILE" ] || {
    echo "NICo REST token file does not exist: $NICO_REST_TOKEN_FILE" >&2
    exit 1
  }
  token=$(cat "$NICO_REST_TOKEN_FILE")
fi
[ -n "$token" ] || {
  echo "NICo REST token is empty" >&2
  exit 1
}

response=$(mktemp)
cleanup() {
  status=$?
  trap - EXIT HUP INT TERM
  if ! rm -f -- "$response"; then
    echo "warning: failed to remove NICo REST readiness response file" >&2
    [ "$status" -ne 0 ] || status=1
  fi
  exit "$status"
}
trap cleanup EXIT HUP INT TERM

probe_url=${NICO_REST_URL%/}/site?pageSize=1
deadline=$(( $(date +%s) + timeout ))
successes=0
last_status=000

while :; do
  remaining=$(( deadline - $(date +%s) ))
  if [ "$remaining" -le 0 ]; then
    echo "NICo REST service did not become ready within ${timeout}s (last HTTP status: $last_status)" >&2
    exit 1
  fi
  budget=$remaining
  [ "$budget" -le 5 ] || budget=5
  : >"$response"
  if last_status=$(printf 'header = "Authorization: Bearer %s"\n' "$token" |
    "$curl_bin" --config - --connect-timeout 2 --max-time "$budget" \
      --silent --show-error --output "$response" --write-out '%{http_code}' \
      --request GET "$probe_url"); then
    :
  else
    last_status=000
  fi

  case "$last_status" in
    2??)
      successes=$(( successes + 1 ))
      if [ "$successes" -ge "$required_successes" ] && [ "$(date +%s)" -lt "$deadline" ]; then
        echo "NICo REST service is ready"
        exit 0
      fi
      ;;
    000|502|503|504)
      successes=0
      ;;
    *)
      echo "NICo REST readiness probe returned HTTP $last_status" >&2
      [ ! -s "$response" ] || cat "$response" >&2
      exit 1
      ;;
  esac

  if [ "$(date +%s)" -ge "$deadline" ]; then
    echo "NICo REST service did not become ready within ${timeout}s (last HTTP status: $last_status)" >&2
    [ ! -s "$response" ] || cat "$response" >&2
    exit 1
  fi
  sleep "$interval"
done
