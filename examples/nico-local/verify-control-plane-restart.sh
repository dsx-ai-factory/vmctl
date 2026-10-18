#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
VM_BIN=${VM_BIN:-$(command -v vm || true)}
machine=nico-local-dpf-nico
wait_seconds=${NICO_LOCAL_RESTART_WAIT_SECONDS:-900}
case "$wait_seconds" in
  ''|*[!0-9]*|0*) echo 'NICO_LOCAL_RESTART_WAIT_SECONDS must be positive decimal seconds' >&2; exit 2 ;;
esac

fingerprint() {
  timeout --kill-after=5s 30s "$VM_BIN" shell "$machine" -- \
    sudo openssl x509 -in /var/snap/microk8s/current/certs/server.crt \
      -noout -fingerprint -sha256
}

before=$(fingerprint)
timeout --kill-after=5s "${wait_seconds}s" "$VM_BIN" stop "$machine"
timeout --kill-after=5s "${wait_seconds}s" "$VM_BIN" start "$machine"

deadline=$(( $(date +%s) + wait_seconds ))
while :; do
  remaining=$((deadline - $(date +%s)))
  if [ "$remaining" -le 0 ]; then
    echo "NICo control plane did not recover within ${wait_seconds}s after restart" >&2
    exit 1
  fi
  budget=$remaining
  [ "$budget" -le 30 ] || budget=30
  if timeout --kill-after=5s "${budget}s" "$VM_BIN" shell "$machine" -- sudo sh -ceu '
      test -d /var/lib/vm/nico-last-cert-refresh
      test ! -d /var/lib/vm/nico-cert-refresh
      /snap/bin/microk8s status --wait-ready >/dev/null
      systemctl is-active --quiet vm-nico-vault-unseal.service
      test "$(/snap/bin/microk8s kubectl get nodes -o name)" = node/nico-control-plane
      /snap/bin/microk8s kubectl rollout status \
        deployment/nico-api -n nico-system --timeout=10s >/dev/null
      /snap/bin/microk8s kubectl rollout status \
        deployment/nico-rest-api -n nico-rest --timeout=10s >/dev/null
    ' 2>/dev/null; then
    break
  fi
  remaining=$((deadline - $(date +%s)))
  if [ "$remaining" -gt 0 ]; then
    [ "$remaining" -le 5 ] || remaining=5
    sleep "$remaining"
  fi
done

after=$(fingerprint)
[ "$after" = "$before" ] || {
  echo "ordinary NICo restart unexpectedly rotated the serving certificate" >&2
  exit 1
}

timeout --kill-after=5s 30s "$VM_BIN" shell "$machine" -- sudo sh -ceu '
  set -a
  . /etc/vm/environment
  set +a
  openssl x509 -in /var/snap/microk8s/current/certs/server.crt \
    -noout -checkhost nico-control-plane >/dev/null
  openssl x509 -in /var/snap/microk8s/current/certs/server.crt \
    -noout -checkip "$NICO_DPF_K8S_API_VIP" >/dev/null
  while IFS= read -r address; do
    test -n "$address" || continue
    test "$address" != "$NICO_DPF_K8S_API_VIP" || continue
    if openssl x509 -in /var/snap/microk8s/current/certs/server.crt \
      -noout -checkip "$address" >/dev/null 2>&1; then
      echo "MicroK8s serving certificate contains host address $address" >&2
      exit 1
    fi
  done <<EOF
$(ip -o address show scope global | awk '\''{address=$4; sub(/\/.*/, "", address); print address}'\'')
$(cat /var/lib/vm/nico-last-cert-refresh/build-addresses)
EOF
'

VM_BIN="$VM_BIN" python3 "$example_dir/verify-service-bgp.py"

echo "NICo pods recovered after restart without rotating again or leaking host addresses"
