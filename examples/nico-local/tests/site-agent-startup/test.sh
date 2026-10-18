#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

test_dir=$(cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(cd -- "$test_dir/../../../.." && pwd)
lab=$repo_root/library/nico/lab/build
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
install -m 0755 "$test_dir/testdata/kubectl.sh" "$fixture/kubectl"
export TEST_STATE=$fixture
export NICO_LOCAL_KUBECTL_BIN=$fixture/kubectl
export NICO_LOCAL_KUBECONFIG=$fixture/kubeconfig
export NICO_LOCAL_TEMPORAL_WAIT_SECONDS=10

# The first real RPC fails despite Kubernetes readiness. Only a successful
# authenticated RPC permits the stuck agent's one-shot initialization to retry.
bash "$lab/start-site-agent.sh" >"$fixture/output" 2>&1
printf 'rpc-unavailable\nrpc-ready\nrestart\nrollout-ready\n' >"$fixture/expected"
cmp "$fixture/expected" "$fixture/operations"
grep -Fq 'warning: Temporal API is not ready; retrying' "$fixture/output"

# Do not turn an unavailable dependency into a restart loop or false success.
: >"$fixture/operations"
result=0
TEST_TEMPORAL_DOWN=true NICO_LOCAL_TEMPORAL_WAIT_SECONDS=1 \
  bash "$lab/start-site-agent.sh" >"$fixture/output" 2>&1 || result=$?
test "$result" -eq 1
grep -Fxq 'Temporal API did not become ready for site-agent startup' "$fixture/output"
grep -Fxq '  system error: fixture: Temporal unavailable' "$fixture/output"
if grep -Eq 'restart|rollout-ready' "$fixture/operations"; then
  echo 'site agent restarted before Temporal became ready' >&2
  exit 1
fi

# Preserve a terminal rollout error rather than declaring the cluster usable.
: >"$fixture/operations"
result=0
TEST_ROLLOUT_FAIL=true bash "$lab/start-site-agent.sh" >"$fixture/output" 2>&1 || result=$?
test "$result" -eq 17
grep -Fxq 'fixture: site-agent rollout failed' "$fixture/output"

# Both image finalization and subsequent cold boots must include the gate.
grep -Fq 'source      = "start-site-agent.sh"' "$lab/Image.pkr.hcl"
grep -Fq 'install -m 0755 /tmp/nico-local-start-site-agent' "$lab/provision.sh"
start_line=$(grep -n '^/usr/local/libexec/nico-local-start-site-agent$' "$lab/finalize.sh" | cut -d: -f1)
publish_line=$(grep -n '^/usr/local/libexec/nico-local-build-pxe-artifacts$' "$lab/finalize.sh" | cut -d: -f1)
test "$start_line" -lt "$publish_line"
echo 'Site-agent startup waits for authenticated Temporal RPC readiness and propagates failures.'
