#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
WAIT_SECONDS=${NICO_LOCAL_AGENT_WAIT_SECONDS:-1200}

guest_status() {
  machine=$1
  "$VM_BIN" --state-dir "$STATE_DIR" shell "$machine" -- sh -ec '
    test -f /run/vm-behavioral-dpu-ready
    systemctl is-active --quiet vm-nico-fnn-adapter.service
    ip -4 -o address show dev admin0 | grep -F "inet 192.168.49."
    python3 - <<"PY"
import ssl
import urllib.request

request = urllib.request.Request(
    "https://127.0.0.1:8765/v1/status",
    headers={"Authorization": "Bearer nico-local-dpu"},
)
context = ssl._create_unverified_context()
with urllib.request.urlopen(request, context=context, timeout=5) as response:
    print(response.read().decode(), end="")
PY
  '
}

for number in 1 2 3; do
  machine="nico-local-dpu-$number"
  deadline=$(( $(date +%s) + WAIT_SECONDS ))
  while :; do
    status=$(guest_status "$machine" 2>/dev/null || true)
    json=$(printf '%s\n' "$status" | tail -n 1)
    if printf '%s' "$json" | jq -e '
      .agent.active == true and
      (.agent.machine_id | type == "string" and length > 0)
    ' >/dev/null 2>&1; then
      machine_id=$(printf '%s' "$json" | jq -r .agent.machine_id)
      echo "$machine: real dpu-agent active and enrolled as $machine_id"
      break
    fi
    if [ "$(date +%s)" -ge "$deadline" ]; then
      echo "$machine did not finish PXE installation and dpu-agent enrollment within ${WAIT_SECONDS}s" >&2
      [ -z "$status" ] || printf '%s\n' "$status" >&2
      exit 1
    fi
    sleep 10
  done
done

echo "all three PXE-installed behavioral DPUs are running enrolled real dpu-agent containers"
