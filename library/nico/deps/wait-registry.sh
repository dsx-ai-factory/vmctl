#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

[ "$#" -le 1 ] || {
  echo "usage: $0 [REGISTRY_URL]" >&2
  exit 2
}

registry_url=${1:-http://localhost:32000/v2/}
attempts=${VM_NICO_REGISTRY_WAIT_ATTEMPTS:-90}
retry_delay=${VM_NICO_REGISTRY_RETRY_DELAY_SECONDS:-2}
case "$attempts:$retry_delay" in
  *[!0-9:]*|0:*|*:)
    echo "NICo registry wait settings must be non-negative integers with at least one attempt" >&2
    exit 2
    ;;
esac

attempt=1
while :; do
  if curl --connect-timeout 2 --max-time 5 \
    --fail --silent --show-error "$registry_url" >/dev/null; then
    exit 0
  else
    status=$?
  fi
  if [ "$attempt" -ge "$attempts" ]; then
    echo "NICo registry did not become ready after $attempt attempts: $registry_url" >&2
    exit "$status"
  fi
  echo "warning: NICo registry is not ready (attempt $attempt/$attempts); retrying" >&2
  sleep "$retry_delay"
  attempt=$((attempt + 1))
done
