#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
test "$1" = --kubeconfig
test "$2" = "$TEST_STATE/kubeconfig"
shift 2
case "$*" in
  '--request-timeout=20s exec -n temporal deployment/temporal-admintools -c admin-tools -- temporal operator namespace list --address temporal-frontend.temporal.svc.cluster.local.:7233 --tls-cert-path /var/secrets/temporal/certs/server-interservice/tls.crt --tls-key-path /var/secrets/temporal/certs/server-interservice/tls.key --tls-ca-path /var/secrets/temporal/certs/server-interservice/ca.crt --tls-server-name interservice.server.temporal.local')
    if [[ ! -f "$TEST_STATE/rpc-attempted" || ${TEST_TEMPORAL_DOWN:-false} == true ]]; then
      touch "$TEST_STATE/rpc-attempted"
      printf 'rpc-unavailable\n' >>"$TEST_STATE/operations"
      echo 'fixture: Temporal unavailable' >&2
      exit 1
    fi
    printf 'rpc-ready\n' >>"$TEST_STATE/operations"
    ;;
  '--request-timeout=20s rollout restart statefulset/nico-rest-site-agent -n nico-rest')
    test "$(tail -n 1 "$TEST_STATE/operations")" = rpc-ready
    printf 'restart\n' >>"$TEST_STATE/operations"
    ;;
  'rollout status statefulset/nico-rest-site-agent -n nico-rest --timeout=300s')
    test "$(tail -n 1 "$TEST_STATE/operations")" = restart
    if [[ ${TEST_ROLLOUT_FAIL:-false} == true ]]; then
      echo 'fixture: site-agent rollout failed' >&2
      exit 17
    fi
    printf 'rollout-ready\n' >>"$TEST_STATE/operations"
    ;;
  *) printf 'unexpected kubectl invocation: %s\n' "$*" >&2; exit 2 ;;
esac
