#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

kubectl=${NICO_LOCAL_KUBECTL_BIN:-/snap/microk8s/current/kubectl}
kubeconfig=${NICO_LOCAL_KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
wait_seconds=${NICO_LOCAL_TEMPORAL_WAIT_SECONDS:-300}
if [[ ! $wait_seconds =~ ^[1-9][0-9]*$ ]]; then
  echo 'NICO_LOCAL_TEMPORAL_WAIT_SECONDS must be a positive integer' >&2
  exit 2
fi

# Image clones cold-start all dependencies together. At the pinned NICo
# revision the agent tries its Temporal connection once, then retries only on
# certificate changes. Pod Ready does not mean that initialization succeeded.
# Reuse NICo's admin-tools mTLS namespace check, not a TCP/Pod readiness check.
echo 'Waiting for the authenticated Temporal API before starting site agents.'
deadline=$((SECONDS + wait_seconds))
last_error='Temporal readiness deadline elapsed'
while :; do
  remaining=$((deadline - SECONDS))
  if (( remaining <= 0 )); then
    printf 'Temporal API did not become ready for site-agent startup\n  endpoint: temporal-frontend.temporal.svc.cluster.local.:7233\n  wait limit: %s seconds\n  system error: %s\n' \
      "$wait_seconds" "$last_error" >&2
    exit 1
  fi
  attempt_timeout=$remaining
  if (( attempt_timeout > 20 )); then attempt_timeout=20; fi
  if last_error=$(timeout --foreground --kill-after=5s "$attempt_timeout" \
      "$kubectl" --kubeconfig "$kubeconfig" --request-timeout=20s \
      exec -n temporal deployment/temporal-admintools -c admin-tools -- \
      temporal operator namespace list --address temporal-frontend.temporal.svc.cluster.local.:7233 \
      --tls-cert-path /var/secrets/temporal/certs/server-interservice/tls.crt \
      --tls-key-path /var/secrets/temporal/certs/server-interservice/tls.key \
      --tls-ca-path /var/secrets/temporal/certs/server-interservice/ca.crt \
      --tls-server-name interservice.server.temporal.local 2>&1); then
    break
  fi
  echo 'warning: Temporal API is not ready; retrying' >&2
  remaining=$((deadline - SECONDS))
  if (( remaining > 0 )); then
    if (( remaining > 5 )); then remaining=5; fi
    sleep "$remaining"
  fi
done

# Retry initialization only after the dependency has recovered. This is a
# cold-start ordering workaround, not a replacement for upstream retry logic.
echo 'Temporal API is ready; restarting site agents to initialize workflows.'
"$kubectl" --kubeconfig "$kubeconfig" --request-timeout=20s \
  rollout restart statefulset/nico-rest-site-agent -n nico-rest
"$kubectl" --kubeconfig "$kubeconfig" \
  rollout status statefulset/nico-rest-site-agent -n nico-rest --timeout=300s
