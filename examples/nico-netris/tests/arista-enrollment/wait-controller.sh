#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
# Run inside the controller after copying emulation-probes.py to this directory.
deadline=$((SECONDS + 6600))
while (( SECONDS < deadline )); do
  # New controller charts replace Graphite with VictoriaMetrics. Their generic
  # readiness check covers every pod, including the database operators.
  if [[ -f /usr/local/libexec/netris/cache/release.json ]]; then
    if [[ -f /var/lib/netris-bootstrap/installed ]] && /usr/local/libexec/netris/ready.sh; then
      echo 'Controller bootstrap and readiness passed'
      exit 0
    fi
    if systemctl is-failed --quiet netris-bootstrap.service; then
      echo 'Controller bootstrap failed; inspect root-only guest logs' >&2
      exit 1
    fi
    sleep 20
    continue
  fi
  graphite_current=false
  # Recheck both template and pod: chart retries and controller cache lag can
  # leave an OnDelete replacement using the old health checks.
  if kubectl --request-timeout=15s -n netris-controller get statefulset netris-controller-graphite >/dev/null 2>&1 &&
      kubectl --request-timeout=15s -n netris-controller get deployment netris-controller-web-service-backend >/dev/null 2>&1; then
    python3 /var/lib/netris-enrollment/emulation-probes.py
    # StatefulSet uses OnDelete in this chart: replace only a pod that still
    # lacks the startup probe, so the TCG adjustment actually takes effect.
    if graphite_pod=$(kubectl --request-timeout=15s -n netris-controller get pod netris-controller-graphite-0 -o json); then
      if python3 -c 'import json,sys; p=json.load(sys.stdin); sys.exit(0 if all(c.get("startupProbe") for c in p["spec"]["containers"]) else 1)' <<< "$graphite_pod"; then
        graphite_current=true
      else
        kubectl --request-timeout=30s -n netris-controller delete pod netris-controller-graphite-0 --wait=false --ignore-not-found
      fi
    fi
  fi
  if [[ $graphite_current == true && -f /var/lib/netris-bootstrap/installed ]] && /usr/local/libexec/netris/ready.sh; then
    echo 'Controller bootstrap and readiness passed'
    exit 0
  fi
  if systemctl is-failed --quiet netris-bootstrap.service; then
    echo 'Controller bootstrap failed; inspect root-only guest logs' >&2
    exit 1
  fi
  sleep 20
done
echo 'Controller readiness exceeded 110 minutes' >&2
exit 124
