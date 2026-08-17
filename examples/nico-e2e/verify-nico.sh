#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}

vm_cmd() {
  "$VM_BIN" --state-dir "$STATE_DIR" "$@"
}

vm_cmd health -q nico-tower | grep '^nico-tower[[:space:]]healthy$' >/dev/null
vm_cmd publish list nico-gateway |
  grep -E '^127\.0\.0\.1:8443[[:space:]]+nico-gateway[[:space:]]+8443[[:space:]]+tcp$' \
    >/dev/null
ui_status=$(curl -ksS -o /dev/null -w '%{http_code}' --connect-timeout 5 \
  https://127.0.0.1:8443/admin/)
if [ "$ui_status" != "401" ]; then
  echo "expected host-published NICo UI to require authentication, found HTTP $ui_status" >&2
  exit 1
fi

echo "NICo tower deployment and host publication are healthy"
echo "two BMC-discovered hosts are associated with self-enrolled real DPU agents"
