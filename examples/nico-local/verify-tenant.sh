#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

VM_BIN=${VM_BIN:-$(command -v vm || true)}
example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$example_dir/topology.sh"
WAIT_SECONDS=${NICO_LOCAL_TENANT_WAIT_SECONDS:-1200}
TENANT_PREFIX=${NICO_LOCAL_TENANT_ADDRESS_PREFIX:-10.123.0.}
SERVER_UNIT=nico-local-dpf-connectivity
[[ $WAIT_SECONDS =~ ^[1-9][0-9]*$ ]] || {
  echo 'NICO_LOCAL_TENANT_WAIT_SECONDS must be positive decimal seconds' >&2
  exit 2
}

# A transport call must not outlive the readiness loop that owns it.
bounded() {
  local budget=30 remaining
  if [[ -n ${deadline:-} ]]; then
    remaining=$((deadline - $(date +%s)))
    (( remaining > 0 )) || return 124
    (( remaining >= budget )) || budget=$remaining
  fi
  timeout --kill-after=1s "${budget}s" "$@"
}

[ -n "$VM_BIN" ] && [ -x "$VM_BIN" ] || {
  echo "installed vm is unavailable in PATH" >&2
  exit 1
}

host_address() {
  number=$1
  bounded "$VM_BIN" shell "nico-local-dpf-host-$number" -- sh -ec '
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
  body=nico-local-dpf-host-$number
  bounded "$VM_BIN" shell "nico-local-dpf-host-$number" -- \
    sudo -n systemd-run --quiet --collect --unit "$SERVER_UNIT" \
      /bin/sh -ec \
      'body=$1; while :; do printf "HTTP/1.0 200 OK\r\nConnection: close\r\n\r\n%s" "$body" | nc -N -l 18080; done' \
      _ "$body"
  for _attempt in $(seq 1 20); do
    if bounded "$VM_BIN" shell "nico-local-dpf-host-$number" -- \
        ss -H -ltn 'sport = :18080' | grep -q .; then
      return 0
    fi
    sleep 1
  done
  echo "connectivity listener did not become ready on host $number" >&2
  return 1
}

stop_http_servers() {
  for number in 1 2; do
    if ! timeout --kill-after=1s 10s "$VM_BIN" shell "nico-local-dpf-host-$number" -- \
      sudo -n systemctl stop "$SERVER_UNIT.service" >/dev/null 2>&1; then
      echo "warning: could not stop connectivity listener on host $number" >&2
    fi
  done
}

trap stop_http_servers EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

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

start_http_server 1
start_http_server 2

response_1=$(bounded "$VM_BIN" shell nico-local-dpf-host-1 -- \
  curl --fail --silent --show-error --retry 20 --retry-connrefused \
    --retry-all-errors --retry-delay 1 --retry-max-time 30 --max-time 5 \
    "http://$host2_address:18080/")
[ "$response_1" = nico-local-dpf-host-2 ] || {
  echo "host 1 received an unexpected response from host 2: $response_1" >&2
  exit 1
}

response_2=$(bounded "$VM_BIN" shell nico-local-dpf-host-2 -- \
  curl --fail --silent --show-error --retry 20 --retry-connrefused \
    --retry-all-errors --retry-delay 1 --retry-max-time 30 --max-time 5 \
    "http://$host1_address:18080/")
[ "$response_2" = nico-local-dpf-host-1 ] || {
  echo "host 2 received an unexpected response from host 1: $response_2" >&2
  exit 1
}

# A small HTTP response can pass while VXLAN silently drops full-sized frames.
for number in 1 2; do
  if [[ $number == 1 ]]; then peer=$host2_address; else peer=$host1_address; fi
  bounded "$VM_BIN" shell "nico-local-dpf-host-$number" -- \
    ping -M do -s 1472 -c 3 -w 10 "$peer"
done

trap - EXIT INT TERM
stop_http_servers
echo "NICo installed hosts 1 and 2; bidirectional HTTP and 1500-byte packets passed ($host1_address <-> $host2_address)."
echo 'NOT TESTED: third-host VPC isolation.'
echo 'UNSUPPORTED: BlueField offload/performance and routed ACL/security-group enforcement; VRF separation is not an ACL test.'
