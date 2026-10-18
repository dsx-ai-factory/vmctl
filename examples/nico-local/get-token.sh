#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

KEYCLOAK_ORIGIN=${NICO_LOCAL_KEYCLOAK_ORIGIN:-http://127.0.0.1:18082}

for command in curl jq; do
  command -v "$command" >/dev/null 2>&1 || {
    echo "$command is required" >&2
    exit 1
  }
done

curl --connect-timeout 5 --max-time 30 \
  --fail --silent --show-error \
  --request POST \
  --header 'Content-Type: application/x-www-form-urlencoded' \
  --data 'grant_type=client_credentials&client_id=ncx-service&client_secret=nico-local-secret' \
  "$KEYCLOAK_ORIGIN/realms/nico/protocol/openid-connect/token" |
  jq -er '.access_token'
