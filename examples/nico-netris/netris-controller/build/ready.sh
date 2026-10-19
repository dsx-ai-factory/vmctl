#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
test -f /var/lib/netris-bootstrap/installed
systemctl is-active --quiet k3s
kubectl --request-timeout=10s -n netris-controller get deployment -o json | python3 -c '
import json, sys
items=json.load(sys.stdin)["items"]
if not items or any(d.get("status",{}).get("availableReplicas",0) < d["spec"].get("replicas",1) for d in items):
    raise SystemExit("Netris deployments are not available")
'
# Deployment availability does not include Graphite or the database StatefulSets.
kubectl --request-timeout=15s get pods -A -o json | python3 -c '
import json, sys
pods=json.load(sys.stdin)["items"]
unready=[]
for pod in pods:
    state=pod.get("status", {})
    if state.get("phase") == "Succeeded":
        continue
    containers=state.get("containerStatuses", [])
    if (pod.get("metadata", {}).get("deletionTimestamp") or state.get("phase") != "Running"
            or not containers or not all(c.get("ready") for c in containers)):
        unready.append(pod["metadata"]["name"])
if not pods or unready:
    raise SystemExit("Netris pods are not ready: " + (", ".join(unready) or "no pods"))
'
host=$(cat /var/lib/netris-bootstrap/hostname)
curl --max-time 10 --fail --silent --show-error --insecure \
  --resolve "$host:443:127.0.0.1" "https://$host/" > /dev/null
