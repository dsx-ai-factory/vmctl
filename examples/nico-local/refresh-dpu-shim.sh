#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
shim_source=${NICO_HARDWARE_SHIM_SOURCE:-$repo_root/../nico-hardware-shim}
shim_binary=${NICO_HARDWARE_SHIM_BINARY:-$shim_source/build/linux-arm64/nico-hardware-shim}
bootstrap_binary=$shim_source/build/linux-arm64/nico-dpu-bootstrap
flint_binary=$shim_source/build/linux-arm64/nico-flint
scout_binary=${NICO_SCOUT_BINARY:-$repo_root/../infra-controller-dante-lab/target-arm64-local/aarch64-unknown-linux-gnu/release/forge-scout}

if [ -z "${NICO_HARDWARE_SHIM_BINARY:-}" ]; then
  just --justfile "$shim_source/Justfile" build-linux-arm64
fi
[ -x "$shim_binary" ] && [ -x "$bootstrap_binary" ] && [ -x "$flint_binary" ] && [ -x "$scout_binary" ] || {
  echo "NICo DPU boundary binaries are missing" >&2
  echo "shim: $shim_binary" >&2
  echo "bootstrap: $bootstrap_binary" >&2
	  echo "flint: $flint_binary" >&2
  echo "Scout: $scout_binary" >&2
  exit 1
}

[ "$#" -gt 0 ] || set -- 1 2 3
for number in "$@"; do
  case "$number" in
    1|2|3) ;;
    *) echo "DPU number must be 1, 2, or 3: $number" >&2; exit 1 ;;
  esac
  machine="nico-local-dpu-$number"
  guest_arch=$(
    "$VM_BIN" --state-dir "$STATE_DIR" shell "$machine" -- uname -m
  )
  [ "$guest_arch" = "aarch64" ] || {
    echo "$machine is $guest_arch; refusing to install the aarch64 DPU boundary" >&2
    echo "recreate the DPU from the current nico-local stack before refreshing it" >&2
    exit 1
  }
  tar -cf - \
      -C "$(dirname "$shim_binary")" "$(basename "$shim_binary")" \
      -C "$(dirname "$bootstrap_binary")" "$(basename "$bootstrap_binary")" \
      -C "$(dirname "$flint_binary")" "$(basename "$flint_binary")" \
      -C "$shim_source/packaging/systemd" nico-dpu-bootstrap.service \
      -C "$example_dir/dpu" \
      vm-nico-scout.service vm-nico-dpu-agent.service vm-nico-dhcp-server.service \
      -C "$(dirname "$scout_binary")" "$(basename "$scout_binary")" |
    "$VM_BIN" --state-dir "$STATE_DIR" shell "$machine" -- sudo sh -ceu '
    staged=$(mktemp -d /tmp/nico-dpu-refresh.XXXXXX)
    trap '\''rm -rf "$staged"'\'' 0 HUP INT TERM
    tar -C "$staged" -xf -
    install -m 0755 "$staged/nico-hardware-shim" /usr/local/bin/nico-hardware-shim
    install -m 0755 "$staged/nico-dpu-bootstrap" /usr/local/bin/nico-dpu-bootstrap
    install -m 0755 "$staged/nico-flint" /usr/local/bin/flint
    install -m 0755 "$staged/forge-scout" /usr/local/bin/forge-scout
    install -m 0644 "$staged/nico-dpu-bootstrap.service" /etc/systemd/system/nico-dpu-bootstrap.service
    install -m 0644 "$staged/vm-nico-scout.service" /etc/systemd/system/vm-nico-scout.service
    install -m 0644 "$staged/vm-nico-dpu-agent.service" /etc/systemd/system/vm-nico-dpu-agent.service
    install -m 0644 "$staged/vm-nico-dhcp-server.service" /etc/systemd/system/vm-nico-dhcp-server.service
    grep -q "^NICO_DNS_ADDRESSES=" /etc/vm/environment ||
      printf "%s\n" "NICO_DNS_ADDRESSES=192.168.49.222" >>/etc/vm/environment
    # The reduced shim persists only its applied VLAN/VNI projection. Remove
    # the obsolete revision-database document; the simultaneously restarted
    # real agent immediately submits its complete current intent again.
    rm -f /var/lib/nico-hardware-shim/state.json
    systemctl daemon-reload
    systemctl enable --now nico-dpu-bootstrap.service
    systemctl restart nico-hardware-shim.service vm-nico-scout.service vm-nico-dpu-agent.service
    for attempt in $(seq 1 60); do
      if systemctl is-active --quiet nico-dpu-bootstrap.service &&
         systemctl is-active --quiet nico-hardware-shim.service &&
         systemctl is-active --quiet vm-nico-scout.service &&
         systemctl is-active --quiet vm-nico-dpu-agent.service; then
        exit 0
      fi
      sleep 1
    done
    systemctl status --no-pager nico-dpu-bootstrap.service nico-hardware-shim.service vm-nico-scout.service vm-nico-dpu-agent.service >&2
    exit 1
  '
  echo "refreshed Go DPU boundary in $machine"
done
