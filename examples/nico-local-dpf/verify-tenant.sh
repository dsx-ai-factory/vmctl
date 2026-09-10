#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

VM_BIN=${VM_BIN:-$(command -v vm || true)}
example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
WAIT_SECONDS=${NICO_LOCAL_TENANT_WAIT_SECONDS:-1200}
TENANT_PREFIX=${NICO_LOCAL_TENANT_ADDRESS_PREFIX:-10.123.0.}
SERVER_UNIT=nico-local-dpf-connectivity
source "$example_dir/hbn-observations.sh"

[ -n "$VM_BIN" ] && [ -x "$VM_BIN" ] || {
  echo "installed vm is unavailable in PATH" >&2
  exit 1
}

VM_BIN="$VM_BIN" "$example_dir/verify-arm-ipxe.sh"

declare -A hbn_pods
pods=$(VM_BIN="$VM_BIN" "$example_dir/guest-dpu-kubectl.sh" get pods \
  -n dpf-operator-system -l app.kubernetes.io/name=hbn -o json)
for number in 1 2 3; do
  address=$("$VM_BIN" shell "nico-local-dpf-dpu-$number" -- \
    ip -4 -j address show dev oob_net0 | jq -er \
      '.[0].addr_info[] | select(.scope == "global") | .local')
  hbn_pods[$number]=$(jq -er --arg address "$address" '
    [.items[] | select(.status.hostIP == $address and .status.phase == "Running") |
      select(any(.status.containerStatuses[]?; .name == "doca-hbn" and .ready)) |
      .metadata.name] | if length == 1 then .[0] else error("expected one Ready HBN pod per DPU") end' <<< "$pods")
done

hbn() {
  local number=$1
  shift
  VM_BIN="$VM_BIN" "$example_dir/guest-dpu-kubectl.sh" exec \
    -n dpf-operator-system "${hbn_pods[$number]}" -c doca-hbn -- "$@"
}

hbn_api() {
  hbn "$1" curl -fsS --max-time 5 --unix-socket /run/nvue/nvue.sock \
    "http://localhost/nvue_v1/$2"
}

tenant_vrf() {
  hbn "$1" ip -j link show dev pf0hpf_if | hbn_tenant_vrf
}

dpu_vnis() {
  local vrf
  vrf=$(tenant_vrf "$1") || return
  hbn_api "$1" "vrf/$vrf" | hbn_l3_vnis
}

assert_native_hbn() {
  local number=$1 status result
  hbn_api "$number" vrf/default/router/bgp/neighbor |
    hbn_bgp_established
  hbn "$number" ip -d -j link show type vxlan |
    jq -e 'length > 0' >/dev/null
  result=0
  status=$(hbn "$number" supervisorctl status nl2doca) || result=$?
  [[ ($result == 0 || $result == 3) && $status == *STOPPED* ]] || {
    echo "DPU $number must explicitly report nl2doca as STOPPED: $status" >&2
    return 1
  }
  "$VM_BIN" shell "nico-local-dpf-dpu-$number" -- sh -ec '
    if sudo -n systemctl is-active --quiet nico-hardware-shim.service; then
      echo "legacy NVUE shim is still active" >&2
      exit 1
    fi
    if ip link show dev nico-vxlan0 >/dev/null 2>&1; then
      echo "legacy synthetic tenant tunnel is still present" >&2
      exit 1
    fi
    for bridge in br-vpc br-sfc br-hbn; do
      [ "$(sudo -n ovs-vsctl get bridge "$bridge" datapath_type)" = netdev ]
    done
  '
}

tenant_prefix() {
  local address
  address=$(hbn "$1" ip -4 -j address show dev pf0hpf_if |
    hbn_tenant_address_prefix "$TENANT_PREFIX") || return
  python3 -c 'import ipaddress,sys; print(ipaddress.ip_network(sys.argv[1], strict=False))' "$address"
}

assert_learned_route() {
  local vrf routes
  vrf=$(tenant_vrf "$1") || return
  routes=$(hbn "$1" ip -j route show vrf "$vrf") || return
  hbn_route_present "$2" "$3" <<< "$routes"
}

assert_tenant_bgp_service() {
  local number=$1 vrf address
  "$VM_BIN" shell "nico-local-dpf-host-$number" -- \
    sudo -n systemctl is-active --quiet nico-local-tenant-bgp.service || {
      echo "NICo tenant BGP configuration is not active on host $number" >&2
      exit 1
    }
  vrf=$(tenant_vrf "$number")
  address=$(host_address "$number")
  hbn_api "$number" "vrf/$vrf/router/bgp/neighbor" |
    jq -e --arg address "$address" '.[$address].state == "established"' >/dev/null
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
  body=nico-local-dpf-host-$number
  "$VM_BIN" shell "nico-local-dpf-host-$number" -- \
    sudo -n systemd-run --quiet --collect --unit "$SERVER_UNIT" \
      /bin/sh -ec \
      'body=$1; while :; do printf "HTTP/1.0 200 OK\r\nConnection: close\r\n\r\n%s" "$body" | nc -N -l 18080; done' \
      _ "$body"
  for _attempt in $(seq 1 20); do
    if "$VM_BIN" shell "nico-local-dpf-host-$number" -- \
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

vni1=
vni2=
vni3=
while :; do
  vni1=$(dpu_vnis 1)
  vni2=$(dpu_vnis 2)
  vni3=$(dpu_vnis 3)
  if [ -n "$vni1" ] && [ "$(printf '%s\n' "$vni1" | wc -l)" -eq 1 ] &&
    [ "$vni1" = "$vni2" ] && ! printf '%s\n' "$vni3" | grep -Fxq "$vni1"; then
    break
  fi
  [ "$(date +%s)" -lt "$deadline" ] || {
    echo "NICo DPF tenant dataplane did not converge within ${WAIT_SECONDS}s" >&2
    printf 'dpu1_vni=%s\ndpu2_vni=%s\ndpu3_vni=%s\n' "$vni1" "$vni2" "$vni3" >&2
    exit 1
  }
  sleep 5
done

for number in 1 2 3; do assert_native_hbn "$number"; done
prefix1=$(tenant_prefix 1)
prefix2=$(tenant_prefix 2)
while ! assert_learned_route 1 "$prefix2" true || ! assert_learned_route 2 "$prefix1" true; do
  [ "$(date +%s)" -lt "$deadline" ] || {
    echo 'Native HBN did not install the remote tenant routes through BGP' >&2
    exit 1
  }
  sleep 5
done
assert_learned_route 3 "$prefix1" false
assert_learned_route 3 "$prefix2" false
"$VM_BIN" shell nico-local-dpf-tor -- sudo -n vtysh -c 'show bgp summary json' |
  fabric_bgp_established
for number in 1 2 3 1b 2b 3b; do
  "$VM_BIN" shell nico-local-dpf-tor -- sudo -n vtysh \
    -c "show bgp neighbor dpu$number json" | fabric_preserves_next_hop "dpu$number"
done
for number in 1 2; do
  assert_tenant_bgp_service "$number"
done

start_http_server 1
start_http_server 2

response_1=$("$VM_BIN" shell nico-local-dpf-host-1 -- \
  curl --fail --silent --show-error --retry 20 --retry-connrefused \
    --retry-all-errors --retry-delay 1 --retry-max-time 30 --max-time 5 \
    "http://$host2_address:18080/")
[ "$response_1" = nico-local-dpf-host-2 ] || {
  echo "host 1 received an unexpected response from host 2: $response_1" >&2
  exit 1
}

response_2=$("$VM_BIN" shell nico-local-dpf-host-2 -- \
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
  "$VM_BIN" shell "nico-local-dpf-host-$number" -- \
    ping -M do -s 1472 -c 3 -w 10 "$peer"
done
result=0
"$VM_BIN" shell nico-local-dpf-host-3 -- ping -c 2 -W 2 "$host1_address" || result=$?
[[ $result == 1 ]] || {
  echo "Host 3 isolation probe did not report unreachable (exit $result)" >&2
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
vni_decimal=$(printf '%d' "$vni1")
echo "NICo installed hosts 1 and 2; native HBN BGP routes, bidirectional HTTP and 1500-byte packets passed over VNI $vni_decimal ($host1_address <-> $host2_address); host 3 stayed isolated."
echo 'UNSUPPORTED: BlueField offload/performance and routed ACL/security-group enforcement; VRF separation is not an ACL test.'
