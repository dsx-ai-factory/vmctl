#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Isolated guest regression using native OVS, never the deployed OVS database.
set -euo pipefail
binary=$(realpath "${1:?built ovsdb-proxy binary}")
[[ $EUID == 0 ]] || { echo 'Run as root inside a lab guest' >&2; exit 1; }
work=$(mktemp -d /tmp/ovp.XXXXXXXX)
namespace=${work##*/}
created=false
db_pid= switch_pid= proxy_pid=
stop_worker() {
  local pid=$1 signal=${2:-TERM} result=0
  if kill -0 "$pid" 2>/dev/null; then kill -"$signal" "$pid"; fi
  wait "$pid" || result=$?
  [[ $result == 0 || $result == 143 || $result == 137 ]]
}
cleanup() {
  local result=$?
  trap - EXIT
  for pid in "$proxy_pid" "$switch_pid" "$db_pid"; do
    if [[ -n $pid ]] && ! stop_worker "$pid"; then
      echo "WARNING: unexpected worker exit: $pid" >&2; result=1
    fi
  done
  if [[ $created == true ]] && ! ip netns delete "$namespace"; then
    echo "WARNING: could not remove namespace $namespace" >&2; result=1
  fi
  echo "OVSDB_REGRESSION_EXIT=$result logs=$work"
  exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
mkdir "$work/native"
export OVS_RUNDIR=$work/native
ip netns add "$namespace"
created=true
ip -n "$namespace" link set lo up
for vf in 3 4; do
  ip -n "$namespace" link add "pf0vf$vf" type veth peer name "peer$vf"
  ip -n "$namespace" link set "pf0vf$vf" up
  ip -n "$namespace" link set "peer$vf" up
done
# Positive and negative hardware fixtures differ only in the ownership alias.
ip -n "$namespace" link set pf0vf3 alias nico-vf-link:dpu:host0:0:3
ovsdb-tool create "$work/native/db" /usr/share/openvswitch/vswitch.ovsschema
start_db() {
  ip netns exec "$namespace" ovsdb-server "$work/native/db" \
    --remote="punix:$work/native/db.sock" --unixctl="$work/native/db.ctl" \
    --pidfile="$work/native/db.pid" --no-chdir >>"$work/db.log" 2>&1 &
  db_pid=$!
  for attempt in {1..50}; do
    [[ -S $work/native/db.sock ]] && return 0
    sleep 0.1
  done
  echo 'Native database did not start' >&2; return 1
}
start_proxy() {
  ip netns exec "$namespace" "$binary" "$work/view" "$work/native" >>"$work/proxy.log" 2>&1 &
  proxy_pid=$!
  for attempt in {1..50}; do
    if "$binary" probe "$work/view/db.sock" 2>/dev/null; then return 0; fi
    sleep 0.1
  done
  echo 'Proxy did not start' >&2; return 1
}
vsctl() { ip netns exec "$namespace" ovs-vsctl --timeout=10 --db="unix:$work/native/db.sock" "$@"; }
start_db
vsctl --no-wait init
ip netns exec "$namespace" ovs-vswitchd "unix:$work/native/db.sock" \
  --unixctl="$work/native/vswitchd.ctl" --pidfile="$work/native/vswitchd.pid" \
  --no-chdir >"$work/vswitchd.log" 2>&1 &
switch_pid=$!
vsctl add-br br-sfc -- set Bridge br-sfc datapath_type=netdev
start_proxy
insert() {
  local endpoint=$1 name=$2 transaction
  transaction=$(jq -nc --arg name "$name" '["Open_vSwitch",
    {op:"insert",table:"Interface","uuid-name":"iface",row:{name:$name,type:"dpdk",mtu_request:9216}},
    {op:"insert",table:"Port","uuid-name":"port",row:{name:$name,interfaces:["set",[["named-uuid","iface"]]]}},
    {op:"mutate",table:"Bridge",where:[["name","==","br-sfc"]],mutations:[["ports","insert",["set",[["named-uuid","port"]]]]]}]')
  ovsdb-client transact "unix:$endpoint" "$transaction" | tee "$work/transaction.json" |
    jq -e 'length==3 and all(.[]; has("error")|not)' >/dev/null
}
expect_port() {
  local name=$1 type=$2 good=$3 port=
  for attempt in {1..50}; do
    port=$(vsctl get Interface "$name" ofport)
    if [[ $good == true && $port =~ ^[1-9][0-9]*$ ]] || [[ $good == false && $port == -1 ]]; then break; fi
    sleep 0.1
  done
  [[ $(vsctl get Interface "$name" type) == "$type" ]]
  [[ $(vsctl get Interface "$name" mtu_request) == 9216 ]]
  if [[ $good == true ]]; then
    [[ $port =~ ^[1-9][0-9]*$ && $(vsctl get Interface "$name" error) == '[]' ]]
  else
    [[ $port == -1 ]]
  fi
  echo "$name: type=$type ofport=$port mtu_request=9216"
}
# Prove the original request fails without the adapter on this same OVS build.
insert "$work/native/db.sock" pf0vf3
expect_port pf0vf3 dpdk false
vsctl del-port br-sfc pf0vf3
for cycle in 1 2; do
  insert "$work/view/db.sock" pf0vf3
  expect_port pf0vf3 system true
  # Native OpenFlow is reachable through the view, without protocol adaptation.
  ovs-ofctl show "unix:$work/view/br-sfc.mgmt" >"$work/openflow-$cycle.log"
  vsctl del-port br-sfc pf0vf3
  [[ $(vsctl --if-exists get Interface pf0vf3 name) == '' ]]
  if [[ $cycle == 1 ]]; then
    stop_worker "$proxy_pid" KILL
    proxy_pid=
    start_proxy
    stop_worker "$db_pid"
    db_pid=
    start_db
  fi
done
insert "$work/view/db.sock" pf0vf4
expect_port pf0vf4 dpdk false
echo 'PASS: native failure without adapter; owned VF create/delete/recreate; proxy crash and DB restart; direct OpenFlow; foreign VF untouched'
