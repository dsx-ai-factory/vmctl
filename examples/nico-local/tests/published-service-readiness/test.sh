#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo_root=$(cd -- "$test_dir/../../../.." && pwd)
check_services=$repo_root/library/nico/lab/build/check-published-services.sh
python3 "$test_dir/test-port-map.py"
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT

cat >"$fixture/kubectl" <<'EOF'
#!/bin/sh
set -eu
test "$1" = --kubeconfig
shift 2
if [ "$1" = rollout ]; then
  test "$2" = status
  test "$3" = deployment/keycloak
  exit 0
fi
test "$1" = get
test "$2" = services
test "$3" = -n
case "$4" in
  nico-system) printf '30084\n' ;;
  nico-rest) printf '30083\n30082\n' ;;
  temporal) printf '30080\n' ;;
  *) exit 2 ;;
esac
EOF
cat >"$fixture/curl" <<'EOF'
#!/bin/sh
set -eu
attempts=0
if [ -s "$CURL_ATTEMPTS_FILE" ]; then
  attempts=$(cat "$CURL_ATTEMPTS_FILE")
fi
attempts=$((attempts + 1))
printf '%s\n' "$attempts" >"$CURL_ATTEMPTS_FILE"
for argument in "$@"; do
  url=$argument
done
case "$url" in
  https://127.0.0.1:30084/admin/)
    if [ "$attempts" -lt 3 ]; then
      exit 7
    fi
    printf 401
    ;;
  http://127.0.0.1:30083/*) printf 401 ;;
  http://127.0.0.1:30082/*) printf "%s" "${KEYCLOAK_STATUS:-200}" ;;
  http://127.0.0.1:30080/) printf 200 ;;
  *) exit 2 ;;
esac
EOF
chmod +x "$fixture/kubectl" "$fixture/curl"

output=$(
  KUBECTL_BIN="$fixture/kubectl" \
  KUBECONFIG="$fixture/kubeconfig" \
  CURL_BIN="$fixture/curl" \
  CURL_ATTEMPTS_FILE="$fixture/curl-attempts" \
  NICO_LOCAL_PUBLISHED_SERVICE_ATTEMPTS=3 \
  NICO_LOCAL_PUBLISHED_SERVICE_INTERVAL=0 \
    "$check_services"
)

[[ "$output" == 'NICo-local published services are ready' ]]
test "$(cat "$fixture/curl-attempts")" -eq 6
echo 'Published NodePort readiness tolerates the post-rollout listener race.'

if KUBECTL_BIN="$fixture/kubectl" KUBECONFIG="$fixture/kubeconfig" \
  CURL_BIN="$fixture/curl" CURL_ATTEMPTS_FILE="$fixture/curl-attempts" \
  KEYCLOAK_STATUS=404 NICO_LOCAL_PUBLISHED_SERVICE_ATTEMPTS=1 \
  "$check_services" >"$fixture/output" 2>&1; then
  echo 'Keycloak discovery 404 incorrectly passed readiness' >&2
  exit 1
fi
grep -Fq 'Keycloak returned HTTP 404' "$fixture/output"
