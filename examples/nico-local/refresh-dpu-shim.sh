#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
shim_source=${NICO_HARDWARE_SHIM_SOURCE:-$repo_root/../nico-hardware-shim}
shim_binary=${NICO_HARDWARE_SHIM_BINARY:-$shim_source/build/bin/nico-hardware-shim}

if [ -z "${NICO_HARDWARE_SHIM_BINARY:-}" ]; then
  just --justfile "$shim_source/Justfile" build-linux-amd64
fi
[ -x "$shim_binary" ] || {
  echo "NICo hardware shim binary is missing or not executable: $shim_binary" >&2
  exit 1
}

for number in 1 2 3; do
  machine="nico-local-dpu-$number"
  "$VM_BIN" --state-dir "$STATE_DIR" shell "$machine" -- sudo sh -ceu '
    staged=/usr/local/bin/.nico-hardware-shim.new
    trap '\''rm -f "$staged"'\'' 0 HUP INT TERM
    dd of="$staged" bs=1M status=none
    chmod 0755 "$staged"
    mv "$staged" /usr/local/bin/nico-hardware-shim
    systemctl restart nico-hardware-shim.service
    for attempt in $(seq 1 60); do
      if systemctl is-active --quiet nico-hardware-shim.service &&
         systemctl is-active --quiet vm-nico-dpu-agent.service; then
        exit 0
      fi
      sleep 1
    done
    systemctl status --no-pager nico-hardware-shim.service vm-nico-dpu-agent.service >&2
    exit 1
  ' <"$shim_binary"
  echo "refreshed Go hardware shim in $machine"
done
