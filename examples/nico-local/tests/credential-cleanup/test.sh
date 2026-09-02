#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo_root=$(cd -- "$test_dir/../../../.." && pwd)
seed_credentials=$repo_root/library/nico/lab/seed-credentials.sh
fixture=$(mktemp -d "${TMPDIR:-/tmp}/nico-local-credential-test.XXXXXX")
trap 'rm -rf -- "$fixture"' EXIT HUP INT TERM

cat >"$fixture/kubectl" <<'SCRIPT'
#!/bin/sh
set -eu
printf '%s\n' "$*" >>"$KUBECTL_CALLS"
case " $* " in
  *' -n vault get secret vaultroottoken '*)
    printf '%s' test-token | base64
    ;;
  *' -n vault exec -i vault-0 -- '*)
    cat >/dev/null
    printf '%s\n' '{"data":{"certificate":"test-certificate","private_key":"test-key","issuing_ca":"test-ca"}}'
    ;;
  *' create secret generic '*)
    printf '%s\n' 'apiVersion: v1' 'kind: Secret'
    ;;
  *' apply -f - '*)
    cat >/dev/null
    ;;
  *' get service nico-api-external '*)
    printf '%s' 192.0.2.10
    ;;
  *' delete job/nico-local-seed-credentials secret/nico-local-admin-client '*)
    if [ "${FAIL_CLEANUP:-false}" = true ]; then
      echo 'simulated API cleanup failure' >&2
      exit 1
    fi
    ;;
  *' delete job nico-local-seed-credentials '*) ;;
  *' delete job/nico-local-seed-credentials '*) ;;
  *' wait --for=condition=Complete job/nico-local-seed-credentials '*) ;;
  *)
    printf 'unexpected kubectl invocation: %s\n' "$*" >&2
    exit 2
    ;;
esac
SCRIPT
chmod 0755 "$fixture/kubectl"

run_seed() {
  KUBECTL_BIN="$fixture/kubectl" \
  KUBECTL_CALLS="$fixture/calls" \
  KUBECONFIG="$fixture/kubeconfig" \
  NICO_LOCAL_REGISTRY_ENDPOINT=registry.example.test \
    "$seed_credentials"
}

run_seed >"$fixture/success"
grep -Fq 'seeded disposable NICo-local BMC, UEFI, and factory credentials' \
  "$fixture/success"
grep -Fq 'secret/nico-local-admin-client secret/nico-local-credential-values' \
  "$fixture/calls"

if FAIL_CLEANUP=true run_seed >"$fixture/failure-output" 2>&1; then
  printf 'credential seeding ignored a failed temporary-secret cleanup.\n' >&2
  exit 1
fi
grep -Fq 'warning: could not remove temporary NICo credential resources' \
  "$fixture/failure-output"
grep -Fq 'system error: simulated API cleanup failure' "$fixture/failure-output"

printf 'NICo-local credential cleanup reports API failures.\n'
