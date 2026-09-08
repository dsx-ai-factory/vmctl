#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

VM_BIN=${VM_BIN:-$(command -v vm || true)}
WAIT_SECONDS=${NICO_LOCAL_TENANT_WAIT_SECONDS:-1200}
TENANT_PREFIX=${NICO_LOCAL_TENANT_ADDRESS_PREFIX:-10.123.0.}
SERVER_UNIT=nico-local-dpf-connectivity

[ -n "$VM_BIN" ] && [ -x "$VM_BIN" ] || {
  echo "installed vm is unavailable in PATH" >&2
  exit 1
}

dpu_vni() {
  number=$1
  "$VM_BIN" shell "nico-local-dpf-dpu-$number" -- sh -ec '
    sudo -n ovs-vsctl show >/dev/null
    if ! sudo -n ovs-vsctl br-exists br-vpc >/dev/null 2>&1; then
      printf "null\n"
      exit 0
    fi
    sudo -n ovs-vsctl get interface vxlan0 options:key | sed "s/\"//g"
  '
}

host_address() {
  number=$1
  "$VM_BIN" shell "nico-local-dpf-host-$number" -- sh -ec '
    ip -4 -o address show scope global |
      while read -r _ _ _ address _; do
        case "$address" in
          "$1"*) printf "%s\n" "${address%/*}"; exit ;;
        esac
      done
  ' _ "$TENANT_PREFIX"
}

start_http_server() {
  number=$1
  "$VM_BIN" shell "nico-local-dpf-host-$number" -- \
    sudo -n systemd-run --quiet --collect --unit "$SERVER_UNIT" \
      /bin/sh -ec \
      'while :; do body=$(hostname); length=${#body}; { printf "HTTP/1.1 200 OK\r\nContent-Length: %s\r\nConnection: close\r\n\r\n%s" "$length" "$body"; } | nc -l 18080; done'
}

stop_http_servers() {
  for number in 1 2; do
    if ! "$VM_BIN" shell "nico-local-dpf-host-$number" -- \
      sudo -n systemctl stop "$SERVER_UNIT.service" >/dev/null 2>&1; then
      echo "warning: could not stop connectivity listener on host $number" >&2
    fi
  done
}

trap stop_http_servers EXIT INT TERM

deadline=$(( $(date +%s) + WAIT_SECONDS ))
host1_address=
host2_address=
while :; do
  host1_address=$(host_address 1 2>/dev/null || true)
  host2_address=$(host_address 2 2>/dev/null || true)
  if [ -n "$host1_address" ] && [ -n "$host2_address" ]; then
    break
  fi
  [ "$(date +%s)" -lt "$deadline" ] || {
    echo "NICo did not install and configure tenant addresses on hosts 1 and 2 within ${WAIT_SECONDS}s" >&2
    exit 1
  }
  sleep 5
done

vni1=null
vni2=null
vni3=null
while :; do
  vni1=$(dpu_vni 1)
  vni2=$(dpu_vni 2)
  vni3=$(dpu_vni 3)
  if [ "$vni1" != null ] && [ "$vni1" = "$vni2" ] && [ "$vni3" != "$vni1" ]; then
    break
  fi
  [ "$(date +%s)" -lt "$deadline" ] || {
    echo "NICo DPF tenant dataplane did not converge within ${WAIT_SECONDS}s" >&2
    printf 'dpu1_vni=%s\ndpu2_vni=%s\ndpu3_vni=%s\n' "$vni1" "$vni2" "$vni3" >&2
    exit 1
  }
  sleep 5
done

start_http_server 1
start_http_server 2

response_1=$("$VM_BIN" shell nico-local-dpf-host-1 -- \
  curl --fail --silent --show-error --retry 20 --retry-connrefused \
    --retry-delay 1 --max-time 5 "http://$host2_address:18080/")
[ "$response_1" = nico-local-dpf-host-2 ] || {
  echo "host 1 received an unexpected response from host 2: $response_1" >&2
  exit 1
}

response_2=$("$VM_BIN" shell nico-local-dpf-host-2 -- \
  curl --fail --silent --show-error --retry 20 --retry-connrefused \
    --retry-delay 1 --max-time 5 "http://$host1_address:18080/")
[ "$response_2" = nico-local-dpf-host-1 ] || {
  echo "host 2 received an unexpected response from host 1: $response_2" >&2
  exit 1
}

for number in 1 2 3; do
  case $number in
    1) vni=$vni1 ;;
    2) vni=$vni2 ;;
    3) vni=$vni3 ;;
  esac
  [ "$vni" = null ] && continue
  flows=$("$VM_BIN" shell "nico-local-dpf-dpu-$number" -- \
    sudo -n ovs-ofctl -O OpenFlow13 dump-flows br-vpc)
  if printf '%s\n' "$flows" | grep -Eq 'dl_vlan|mod_vlan_vid|strip_vlan|push_vlan|pop_vlan'; then
    echo "DPU $number unexpectedly programs host-side VLAN actions" >&2
    printf '%s\n' "$flows" >&2
    exit 1
  fi
done

trap - EXIT INT TERM
stop_http_servers
echo "NICo installed hosts 1 and 2; bidirectional HTTP passed over DPF VNI $vni1 ($host1_address <-> $host2_address)"
