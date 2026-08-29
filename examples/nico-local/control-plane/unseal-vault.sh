#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

microk8s=/snap/bin/microk8s

kubectl() {
  "$microk8s" kubectl "$@"
}

timeout --foreground 900 "$microk8s" status --wait-ready
for attempt in $(seq 1 180); do
  status=$(
    kubectl exec -n vault vault-0 -c vault -- \
      vault status -tls-skip-verify -format=json 2>/dev/null || true
  )
  if printf '%s' "$status" | jq -e \
      '(.initialized | type == "boolean") and (.sealed | type == "boolean")' \
      >/dev/null 2>&1; then
    initialized=$(printf '%s' "$status" | jq -r '.initialized')
    sealed=$(printf '%s' "$status" | jq -r '.sealed')
    if [ "$initialized" != true ]; then
      echo "Vault is not initialized; the image-build initialization did not persist" >&2
      exit 1
    fi
    if [ "$sealed" = false ]; then
      echo "Vault is unsealed"
      exit 0
    fi

    keys=$(kubectl get secret vaultunsealkeys -n vault -o json 2>/dev/null || true)
    if printf '%s' "$keys" | jq -e '.data | type == "object"' >/dev/null 2>&1; then
      for index in 0 1 2; do
        if ! key=$(printf '%s' "$keys" | \
            jq -r --arg index "$index" '.data[$index] // empty' | base64 -d); then
          echo "warning: Vault unseal key $index is malformed; retrying" >&2
          break
        fi
        if [ -z "$key" ]; then
          echo "warning: Vault unseal key $index is not available; retrying" >&2
          break
        fi
        if ! kubectl exec -n vault vault-0 -c vault -- \
            vault operator unseal -tls-skip-verify "$key" >/dev/null 2>&1; then
          echo "warning: Vault rejected unseal key $index; retrying" >&2
          break
        fi
      done
    else
      echo "warning: Vault unseal-key secret is not available; retrying" >&2
    fi
  elif [ "$attempt" -eq 1 ] || [ $((attempt % 12)) -eq 0 ]; then
    echo "warning: Vault status is not available on attempt $attempt; retrying" >&2
  fi
  sleep 5
done

echo "Vault could not be unsealed within 15 minutes" >&2
exit 1
