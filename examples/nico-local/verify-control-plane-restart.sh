#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$(command -v vm || true)}
machine=nico-local-dpf-nico

fingerprint() {
  "$VM_BIN" shell "$machine" -- \
    sudo openssl x509 -in /var/snap/microk8s/current/certs/server.crt \
      -noout -fingerprint -sha256
}

before=$(fingerprint)
"$VM_BIN" stop "$machine"
"$VM_BIN" start "$machine"

for attempt in $(seq 1 180); do
  if "$VM_BIN" shell "$machine" -- sudo sh -ceu '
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
  if [ "$attempt" -eq 180 ]; then
    echo "NICo control plane did not recover after restart" >&2
    exit 1
  fi
  sleep 5
done

after=$(fingerprint)
[ "$after" = "$before" ] || {
  echo "ordinary NICo restart unexpectedly rotated the serving certificate" >&2
  exit 1
}

"$VM_BIN" shell "$machine" -- sudo sh -ceu '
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
