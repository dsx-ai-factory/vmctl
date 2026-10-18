#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu
test_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
nico_dir=$(CDPATH= cd -- "$test_dir/../../build" && pwd)
fixture=$(mktemp -d)
trap 'rm -r -- "$fixture"' EXIT HUP INT TERM

# The old implementation rewrote this upstream template on disk.
if [ -f "$nico_dir/prepare-api-chart.py" ]; then
  echo 'API rollout must be configured through Kubernetes, not upstream chart source' >&2
  exit 1
fi
mkdir -p "$fixture/source/helm/charts/nico-api/templates" "$fixture/runtime"
printf 'spec:\n  strategy:\n    type: RollingUpdate\n' >"$fixture/template.original"
cp "$fixture/template.original" "$fixture/source/helm/charts/nico-api/templates/deployment.yaml"
printf '%s\n' '{"spec":{"replicas":1,"strategy":{"type":"RollingUpdate","rollingUpdate":{"maxSurge":"25%"}},"template":{"keep":"native"}}}' >"$fixture/deployment.json"
cat >"$fixture/microk8s" <<'SCRIPT'
#!/usr/bin/env python3
import json
import os
import pathlib
import sys

args = sys.argv[1:]
root = pathlib.Path(os.environ["ROLLOUT_FIXTURE"])
with (root / "calls").open("a") as log:
    log.write(json.dumps(args) + "\n")
if args[:2] in [["status", "--wait-ready"], ["helm3", "upgrade"], ["kubectl", "apply"]]:
    sys.exit(0)
if args[:3] == ["kubectl", "rollout", "restart"]:
    assert args[3:] == ["deployment/nico-unbound", "-n", "nico-system"], args
    sys.exit(24 if os.environ.get("DNS_FAIL") == "restart" else 0)
if args[:3] == ["kubectl", "rollout", "status"]:
    assert args[3:] == ["deployment/nico-unbound", "-n", "nico-system", "--timeout=5m"], args
    sys.exit(25 if os.environ.get("DNS_FAIL") == "status" else 0)
assert args[:-1] == ["kubectl", "--request-timeout=30s", "patch", "deployment/nico-api",
                    "-n", "nico-system", "--type=merge", "-p"], args
patch = json.loads(args[-1])
assert patch == {"spec": {"strategy": {"type": "Recreate", "rollingUpdate": None}}}, patch
if os.environ.get("ROLLOUT_FAIL") == "true":
    sys.exit(23)
path = root / "deployment.json"
deployment = json.loads(path.read_text())
deployment["spec"]["strategy"] = {"type": "Recreate"}
path.write_text(json.dumps(deployment))
SCRIPT
chmod +x "$fixture/microk8s"
export ROLLOUT_FIXTURE="$fixture"
export VM_NICO_MICROK8S_COMMAND="$fixture/microk8s"
export VM_NICO_CONFIGURE_API_ROLLOUT_COMMAND="$nico_dir/configure-api-rollout.sh"

sh "$nico_dir/configure-api-rollout.sh"
cp "$fixture/deployment.json" "$fixture/deployment.expected"
sh "$nico_dir/configure-api-rollout.sh"
cmp "$fixture/deployment.expected" "$fixture/deployment.json"
if ROLLOUT_FAIL=true sh "$nico_dir/configure-api-rollout.sh"; then
  echo 'API rollout configuration ignored a Kubernetes failure' >&2
  exit 1
else
  test "$?" -eq 23
fi

# Exercise the real topology writer: reapply the setting after Helm, including
# deferred first boot, without starting pods or touching the source template.
cat >"$fixture/prepare-values.py" <<'PY'
import pathlib
import sys
pathlib.Path(sys.argv[2]).write_text("{}\n")
PY
printf 'NICO_CONFIGURE_TOPOLOGY=true\nNICO_SITE_METALLB_INTERNAL_RANGE=192.0.2.1-192.0.2.2\nNICO_SITE_METALLB_EXTERNAL_RANGE=192.0.2.3-192.0.2.4\n' >"$fixture/environment"
printf '{}\n' >"$fixture/metallb.yaml"
printf 'localhost:32000/nico\n' >"$fixture/registry"
printf 'nico-local\n' >"$fixture/tag"
for mode in dpf pxe; do
  printf '%s\n' "$mode" >"$fixture/mode"
  : >"$fixture/calls"
  run_topology() {
  VM_NICO_ENVIRONMENT_FILE="$fixture/environment" \
  VM_NICO_PREPARE_CORE_VALUES_COMMAND="$fixture/prepare-values.py" \
  VM_NICO_METALLB_TEMPLATE="$fixture/metallb.yaml" \
  VM_NICO_SOURCE_DIR="$fixture/source" \
  VM_NICO_TOPOLOGY_RUNTIME_DIR="$fixture/runtime" \
  VM_NICO_IMAGE_REGISTRY_FILE="$fixture/registry" \
  VM_NICO_IMAGE_TAG_FILE="$fixture/tag" \
  VM_NICO_PROVISIONING_MODE_FILE="$fixture/mode" \
  VM_NICO_CONTROL_PLANE_ARCHITECTURE=arm64 \
  VM_NICO_DEFER_APPLICATION_START=true \
    sh "$nico_dir/configure-topology.sh"
  }
  run_topology
  python3 - "$fixture" <<'PY'
import json
import pathlib
import sys
root = pathlib.Path(sys.argv[1])
calls = [json.loads(line) for line in (root / "calls").read_text().splitlines()]
assert len(calls) == 6, calls
assert calls[2][:2] == ["helm3", "upgrade"], calls
assert "nico-api.replicas=0" in calls[2], calls
assert calls[3][:4] == ["kubectl", "rollout", "restart", "deployment/nico-unbound"], calls
assert calls[4][:4] == ["kubectl", "rollout", "status", "deployment/nico-unbound"], calls
assert calls[-1][2:4] == ["patch", "deployment/nico-api"], calls
assert json.loads((root / "deployment.json").read_text()) == {
    "spec": {"replicas": 1, "strategy": {"type": "Recreate"}, "template": {"keep": "native"}}}
PY
  for failure in restart status; do
    : >"$fixture/calls"
    result=0
    DNS_FAIL=$failure run_topology || result=$?
    case "$failure" in
      restart) test "$result" -eq 24 ;;
      status) test "$result" -eq 25 ;;
    esac
    if grep -q '"patch"' "$fixture/calls"; then
      echo 'topology continued after failed DNS rollout' >&2
      exit 1
    fi
  done
done
cmp "$fixture/template.original" "$fixture/source/helm/charts/nico-api/templates/deployment.yaml"
echo 'API rollout configuration preserves upstream chart source and reapplies after Helm.'
