#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
shim_source=${NICO_HARDWARE_SHIM_SOURCE:-$repo_root/../nico-hardware-shim}
shim_binary=${NICO_HARDWARE_SHIM_BINARY:-$shim_source/build/bin/nico-hardware-shim}
bootstrap_binary=$shim_source/build/bin/nico-dpu-bootstrap

if [ -z "${NICO_HARDWARE_SHIM_BINARY:-}" ]; then
  just --justfile "$shim_source/Justfile" build-linux-amd64
fi
[ -x "$shim_binary" ] && [ -x "$bootstrap_binary" ] || {
  echo "NICo DPU binaries are missing under $shim_source/build/bin" >&2
  exit 1
}

for number in 1 2 3; do
  machine="nico-local-dpu-$number"
  tar -C "$shim_source" -cf - \
      build/bin/nico-hardware-shim \
      build/bin/nico-dpu-bootstrap \
      packaging/systemd/nico-dpu-bootstrap.service \
      -C "$example_dir/dpu" \
      vm-nico-dpu-agent.service vm-nico-dhcp-server.service |
    "$VM_BIN" --state-dir "$STATE_DIR" shell "$machine" -- sudo sh -ceu '
    staged=$(mktemp -d /tmp/nico-dpu-refresh.XXXXXX)
    trap '\''rm -rf "$staged"'\'' 0 HUP INT TERM
    tar -C "$staged" -xf -
    install -m 0755 "$staged/build/bin/nico-hardware-shim" /usr/local/bin/nico-hardware-shim
    install -m 0755 "$staged/build/bin/nico-dpu-bootstrap" /usr/local/bin/nico-dpu-bootstrap
    install -m 0644 "$staged/packaging/systemd/nico-dpu-bootstrap.service" /etc/systemd/system/nico-dpu-bootstrap.service
    install -m 0644 "$staged/vm-nico-dpu-agent.service" /etc/systemd/system/vm-nico-dpu-agent.service
    install -m 0644 "$staged/vm-nico-dhcp-server.service" /etc/systemd/system/vm-nico-dhcp-server.service
    grep -q "^NICO_DNS_ADDRESSES=" /etc/vm/environment ||
      printf "%s\n" "NICO_DNS_ADDRESSES=192.168.49.222" >>/etc/vm/environment
    systemctl daemon-reload
    systemctl enable --now nico-dpu-bootstrap.service
    systemctl restart nico-hardware-shim.service vm-nico-dpu-agent.service
    for attempt in $(seq 1 60); do
      if systemctl is-active --quiet nico-dpu-bootstrap.service &&
         systemctl is-active --quiet nico-hardware-shim.service &&
         systemctl is-active --quiet vm-nico-dpu-agent.service; then
        exit 0
      fi
      sleep 1
    done
    systemctl status --no-pager nico-dpu-bootstrap.service nico-hardware-shim.service vm-nico-dpu-agent.service >&2
    exit 1
  '
  echo "refreshed Go DPU boundary in $machine"
done
