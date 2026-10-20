#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
umask 077
state=/var/lib/netris-bootstrap
install -d -m 0700 "$state"
[[ ! -e $state/installed ]] || exit 0
[[ $(uname -m) == x86_64 ]] || { echo 'Netris requires an x86_64 guest.' >&2; exit 1; }
# Credentials and cluster identities are generated only inside the runtime VM.
if [[ ! -s $state/admin-password ]]; then
  python3 -c 'import secrets; print(secrets.token_hex(24))' > "$state/admin-password"
fi
host=netris.nico-netris.test
if [[ -r /etc/vm/environment ]]; then
  # vm owns this root-managed environment file.
  source /etc/vm/environment
  host=${NETRIS_HOSTNAME:-$host}
fi
[[ $host =~ ^[A-Za-z0-9][A-Za-z0-9.-]*[A-Za-z0-9]$ ]] || { echo 'Invalid Netris hostname.' >&2; exit 1; }
printf '%s\n' "$host" > "$state/hostname"
echo 'Initializing Netris from build-time software cache; detailed output stays in the root-only install log.'
attempt_log=$(mktemp "$state/install.XXXXXXXX.log")
ln -sfn "${attempt_log##*/}" "$state/install.log"
if ! timeout 100m python3 /usr/local/libexec/netris/bootstrap-helm.py > "$attempt_log" 2>&1; then
  echo "Netris installation failed; inspect $state/install.log inside the guest." >&2
  exit 1
fi
kubectl -n netris-controller wait --for=condition=Available deployment --all --timeout=10m > "$state/readiness.log" 2>&1
kubectl -n netris-controller get deployment -o json | python3 -c '
import json, sys
items=json.load(sys.stdin)["items"]
if not items or any(d.get("status",{}).get("availableReplicas",0) < d["spec"].get("replicas",1) for d in items):
    raise SystemExit("Netris deployments are not available")
'
curl --fail --silent --show-error --insecure --resolve "$host:443:127.0.0.1" "https://$host/" > /dev/null
touch "$state/installed"
/usr/local/libexec/netris/ready.sh
echo 'Netris controller installed; runtime administrator credentials remain in the root-only state directory.'
