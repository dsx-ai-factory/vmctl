#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
NICO_HARDWARE_SHIM_SOURCE=${NICO_HARDWARE_SHIM_SOURCE:-$repo_root/../nico-hardware-shim}
POWER_CONTROLLER_BIN=${NICO_VM_POWER_CONTROLLER_BIN:-$NICO_HARDWARE_SHIM_SOURCE/build/bin/nico-vm-power-controller}
POWER_CONTROLLER_PORT=${NICO_REDFISH_POWER_VSOCK_PORT:-4051}
unit=nico-local-vm-power-controller.service

absolute_path() {
  path=$1
  directory=$(CDPATH= cd -- "$(dirname -- "$path")" && pwd)
  printf '%s/%s\n' "$directory" "$(basename -- "$path")"
}

VM_BIN=$(absolute_path "$VM_BIN")
STATE_DIR=$(absolute_path "$STATE_DIR")
POWER_CONTROLLER_BIN=$(absolute_path "$POWER_CONTROLLER_BIN")

[ -x "$VM_BIN" ] || { echo "repository-built vm binary is missing: $VM_BIN" >&2; exit 1; }
[ -x "$POWER_CONTROLLER_BIN" ] || { echo "Go VM power controller is missing: $POWER_CONTROLLER_BIN" >&2; exit 1; }

# Register this exact vm executable as the long-lived runtime owner before the
# BMC controller begins issuing lifecycle requests through it. Setup is
# idempotent and restarts only the daemon; detached guests survive that restart.
"$VM_BIN" setup
systemctl --user is-active --quiet vm-daemon.service || {
  echo "vm user runtime daemon did not become active" >&2
  exit 1
}

if systemctl --user is-active --quiet "$unit"; then
  systemctl --user stop "$unit"
fi
systemctl --user reset-failed "$unit" >/dev/null 2>&1 || true
for attempt in $(seq 1 30); do
  [ "$(systemctl --user show "$unit" --property=LoadState --value 2>/dev/null || true)" != loaded ] && break
  sleep 0.1
done

set -- \
  "$POWER_CONTROLLER_BIN" \
  --vm-bin "$VM_BIN" \
  --state-dir "$STATE_DIR" \
  --port "$POWER_CONTROLLER_PORT"
for number in 1 2 3; do
  set -- "$@" \
    --pair "nico-local-host-bmc-$number=nico-local-host-$number" \
    --pair "nico-local-dpu-bmc-$number=nico-local-dpu-$number"
done

systemd-run --user --unit "$unit" --collect \
  --property=Restart=on-failure --property=RestartSec=2s -- "$@" >/dev/null
for attempt in $(seq 1 30); do
  if systemctl --user is-active --quiet "$unit"; then
    echo "started $unit on host vsock port $POWER_CONTROLLER_PORT"
    exit 0
  fi
  sleep 1
done
systemctl --user status "$unit" --no-pager >&2 || true
echo "timed out starting $unit" >&2
exit 1
