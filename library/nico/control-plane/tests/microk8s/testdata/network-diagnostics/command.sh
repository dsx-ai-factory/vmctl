#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -eu

name=$(basename "$0")
printf '%s %s\n' "$name" "$*" >>"$VM_NICO_DIAGNOSTIC_TEST_LOG"
case "$name" in
  uname)
    test "$*" = '-m'
    printf 'unsupported-test-architecture\n'
    ;;
  kubectl)
    case "$*" in
      '--request-timeout=10s get services --all-namespaces -o custom-columns='*)
        printf 'dpf-operator-system bfb-registry NodePort 8082 30233\n'
        ;;
      '--request-timeout=10s get pods --all-namespaces -o custom-columns='*SCHEDULED:*)
        printf 'nico-system nico-api-replacement False Unschedulable 8Gi\n'
        ;;
      '--request-timeout=10s get pods --all-namespaces -o custom-columns='*)
        printf 'nico-system example-pod 192.0.2.1 10.0.0.1 true 8080\n'
        ;;
      '--request-timeout=10s get nodes -o custom-columns='*)
        printf 'nico-control-plane 33554432Ki 33030144Ki\n'
        ;;
      '--request-timeout=10s get events --all-namespaces --field-selector type=Warning --sort-by=.metadata.creationTimestamp -o custom-columns='*)
        printf 'nico-system nico-api-replacement FailedScheduling 0/1 nodes are available: 1 Insufficient memory\n'
        if [ "${VM_NICO_DIAGNOSTIC_TEST_FAIL:-}" = events ]; then exit 9; fi
        ;;
      *) echo 'unexpected kubectl invocation' >&2; exit 2 ;;
    esac
    if [ "${VM_NICO_DIAGNOSTIC_TEST_FAIL:-}" = kubectl ]; then exit 7; fi
    ;;
  ss)
    test "$*" = '-H -l -n -t -u -p'
    printf 'LISTEN 0 128 0.0.0.0:30233 0.0.0.0:*\n'
    if [ "${VM_NICO_DIAGNOSTIC_TEST_FAIL:-}" = ss ]; then exit 8; fi
    ;;
  setup)
    attempt=0
    if [ -f "$VM_NICO_DIAGNOSTIC_TEST_ATTEMPT" ]; then
      read -r attempt <"$VM_NICO_DIAGNOSTIC_TEST_ATTEMPT"
    fi
    attempt=$((attempt + 1))
    printf '%s\n' "$attempt" >"$VM_NICO_DIAGNOSTIC_TEST_ATTEMPT"
    if [ "$attempt" -le "${VM_NICO_DIAGNOSTIC_TEST_FAILURES:-1}" ]; then
      echo 'Service temporal-web: NodePort 30233 is already allocated' >&2
      exit 23
    fi
    ;;
  *) echo 'unexpected fixture name' >&2; exit 2 ;;
esac
