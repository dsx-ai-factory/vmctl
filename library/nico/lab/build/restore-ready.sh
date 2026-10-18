#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -eu
ready=${VM_NICO_READY_FILE:-/run/vm-nico-control-plane-ready}
bootstrap=${VM_NICO_BOOTSTRAP_FILE:-/var/lib/cloud/instance/sem/config_scripts_user}
environment=${VM_NICO_ENVIRONMENT_FILE:-/etc/vm/environment}
cert_history=${VM_NICO_CERT_HISTORY:-/var/lib/vm/nico-last-cert-refresh}
cert_active=${VM_NICO_CERT_ACTIVE:-/var/lib/vm/nico-cert-refresh}
ip_command=${VM_NICO_IP_COMMAND:-/usr/sbin/ip}
microk8s=${VM_NICO_MICROK8S_COMMAND:-/snap/bin/microk8s}
published=${VM_NICO_PUBLISHED_COMMAND:-/usr/local/libexec/nico-local-check-published-services}
fail() { printf 'NICo readiness recovery failed: %s\n' "$1" >&2; exit 1; }
# Clear stale success before any check. The environment file is inspected only
# for the optional OOB key; it is never sourced or printed.
rm -f -- "$ready" || fail 'cannot remove prior readiness marker'
test -f "$bootstrap" || fail 'prior cloud-init bootstrap has not completed'
test -r "$environment" || fail 'runtime environment file is unavailable'
bridge() {
 details=$("$ip_command" -d link show dev "$1") || fail "cannot inspect bridge $1"
 case "$details" in *' bridge '*) ;; *) fail "$1 is not a bridge";; esac
}
bridge nico-vm-admin
if grep -q '^NICO_OOB_MAC=' "$environment"; then
 bridge nico-vm-oob
else
 status=$?
 test "$status" -eq 1 || fail 'cannot inspect optional OOB configuration'
fi
bridge nico-vm-fabric
test -d "$cert_history" || fail 'certificate refresh history is absent'
test ! -d "$cert_active" || fail 'certificate refresh is still active'
timeout --foreground --kill-after=5s 60s "$microk8s" status --wait-ready >/dev/null || fail 'MicroK8s is not ready'
nodes=$(timeout --foreground --kill-after=5s 30s "$microk8s" kubectl --request-timeout=20s get nodes -o name) || fail 'cannot query control-plane node'
test "$nodes" = node/nico-control-plane || fail 'unexpected control-plane node set'
timeout --foreground --kill-after=5s 30s "$microk8s" kubectl --request-timeout=20s rollout status deployment/nico-api -n nico-system --timeout=10s >/dev/null || fail 'NICo API rollout is not ready'
timeout --foreground --kill-after=5s 30s "$microk8s" kubectl --request-timeout=20s rollout status deployment/nico-rest-api -n nico-rest --timeout=10s >/dev/null || fail 'NICo REST rollout is not ready'
"$published" >/dev/null || fail 'published services are not ready'
: > "$ready" || fail 'cannot publish readiness marker'
printf '%s\n' 'NICo control-plane readiness revalidated after boot'
