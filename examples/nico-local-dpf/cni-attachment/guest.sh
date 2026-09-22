#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Direct CNI test on ONE reserved SF, or one owned by a whole disposable VM.
set -euo pipefail
[[ $EUID == 0 && $# == 3 ]] || { echo 'usage: sudo guest.sh WORKDIR POD_UID SF_DEVICE_ID' >&2; exit 2; }
work=$1
pod_uid=$2
device=$3
[[ $work == /tmp/nico-cni-attachment.* && -x $work/ovs ]]
[[ $pod_uid == disposable || $pod_uid =~ ^[0-9a-f-]{36}$ ]]
[[ $device =~ ^mlx5_core.sf\.([0-9]+)$ ]]
aux=/sys/bus/auxiliary/devices/$device
sfnum=$(cat "$aux/sfnum")
parent=$(dirname "$(readlink -f "$aux")")
endpoint=$(basename "$(find "$aux/net" -mindepth 1 -maxdepth 1 -print -quit)")
representor=$(devlink -j port show | jq -er --arg device "pci/${parent##*/}/" --argjson number "$sfnum" '
  [.port | to_entries[] | select(.key | startswith($device)) |
   select(.value.flavour == "pcisf" and .value.sfnum == $number) | .value.netdev] |
  if length == 1 then .[0] else error("expected one native SF representor") end')
suffix=${work##*.}
bridge=ct${suffix:0:8}
namespace=nico-cni-$suffix
export CNI_PATH=/opt/cni/bin CNI_IFNAME=test0 CNI_ARGS=
stock_binary=${CNI_TEST_STOCK:-/opt/cni/bin/ovs}
adapter_binary=${CNI_TEST_ADAPTER:-$work/ovs}
[[ -x $stock_binary && -x $adapter_binary ]]
export NICO_OVS_CNI_UPSTREAM=${NICO_OVS_CNI_UPSTREAM:-$stock_binary}
export CNI_NETNS=/var/run/netns/$namespace
bridge_created=false
namespace_created=false
active=false
binary=
request=
original_up=false
checks_failed=false
socket=unix:/var/run/openvswitch/db.sock
source "$work/ownership.sh"

assert_reserved() {
  assert_cni_owner "$pod_uid" "$device" "$work"
}

cleanup() {
  local result=$? cleanup_failed=false
  trap - EXIT INT TERM
  if [[ $active == true ]]; then
    if ! CNI_COMMAND=DEL "$binary" < "$request" > "$work/cleanup-del.json" 2> "$work/cleanup-del.log"; then
      echo 'warning: CNI cleanup failed; recovering only the reserved test SF' >&2
      cleanup_failed=true
    fi
  fi
  # Return the reserved SF explicitly before removing the test namespace.
  if [[ $namespace_created == true ]]; then
    for name in "$CNI_IFNAME" "$endpoint"; do
      if ip -n "$namespace" link show dev "$name" >/dev/null 2>&1; then
        if ! ip netns exec "$namespace" ip link set dev "$name" netns "$$"; then
          echo "cleanup failed: reserved SF remains in $namespace; keep reservation pod $pod_uid" >&2
          exit 1
        fi
        if [[ $name != "$endpoint" ]]; then
          if ! ip link set dev "$name" name "$endpoint"; then
            echo "cleanup failed: restore reserved SF name $name to $endpoint" >&2
            exit 1
          fi
        fi
      fi
    done
    if ! ip netns delete "$namespace"; then cleanup_failed=true; fi
  fi
  if [[ $bridge_created == true ]]; then
    if ! ovs-vsctl --timeout=10 del-br "$bridge"; then cleanup_failed=true; fi
  fi
  if ! ip link show dev "$endpoint" >/dev/null; then
    echo 'cleanup failed: reserved SF endpoint is missing; keep reservation pod' >&2
    exit 1
  fi
  if ip -j address show dev "$endpoint" | jq -e 'any(.[].addr_info[]; .local == "198.18.254.2")' >/dev/null; then
    if ! ip address del 198.18.254.2/30 dev "$endpoint"; then cleanup_failed=true; fi
  fi
  if [[ $original_up == false ]]; then
    if ! ip link set dev "$endpoint" down; then cleanup_failed=true; fi
  fi
  if [[ $cleanup_failed == true ]]; then exit 1; fi
  touch "$work/sf-returned"
  echo "CLEANUP: returned $device; removed only test bridge and namespace"
  exit "$result"
}

assert_reserved || { echo 'SF ownership verification failed' >&2; exit 1; }
ip -j link show dev "$endpoint" > "$work/original-link.json"
if jq -e '.[0].flags | index("UP") != null' "$work/original-link.json" >/dev/null; then original_up=true; fi
if ovs-vsctl --timeout=10 iface-to-br "$representor" > "$work/existing-bridge" 2>/dev/null; then
  echo "refusing an already attached SF: $representor" >&2
  exit 1
fi
[[ $(ip route show 198.18.254.0/30 | wc -l) == 0 ]]
ip -j address show dev "$endpoint" > "$work/original-addresses.json"
if ! assert_unconfigured_endpoint "$work/original-addresses.json"; then
  echo 'refusing an SF with configured non-link-local addresses:' >&2
  cat "$work/original-addresses.json" >&2
  exit 1
fi
[[ ! -e $CNI_NETNS ]]
if ovs-vsctl --timeout=10 br-exists "$bridge"; then echo 'test bridge collision' >&2; exit 1; fi
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

ovs-vsctl --timeout=10 add-br "$bridge" -- set Bridge "$bridge" datapath_type=netdev external_ids:nico-cni-test="$pod_uid"
bridge_created=true
ip link set dev "$bridge" up
ip address add 198.18.254.1/30 dev "$bridge"
ip netns add "$namespace"
namespace_created=true
ip -n "$namespace" link set lo up
jq -n --arg bridge "$bridge" --arg device "$device" --arg name "$namespace" --arg socket "$socket" '{
  cniVersion:"0.4.0",name:$name,type:"ovs",bridge:$bridge,deviceID:$device,
  interface_type:"dpdk",socket_file:$socket,
  ipam:{type:"static",addresses:[{address:"198.18.254.2/30"}]}
}' > "$work/request.json"

iterations=(stock adapted repeat)
if [[ $pod_uid == disposable ]]; then
  # Exercise the actual shipped CNI's MTU precedence and both veth ends, not
  # just the JSON adapter. Never change retained SF MTUs for this extra slice.
  jq '.mtu=9000 | .args.cni.mtu=1500' "$work/request.json" > "$work/uplink-request.json"
  iterations+=(uplink uplink-repeat)
fi
for iteration in "${iterations[@]}"; do
  assert_reserved
  export CNI_CONTAINERID=$namespace-$iteration
  request=$work/request.json
  if [[ $iteration == uplink* ]]; then
    export CNI_IFNAME=p0_if
    request=$work/uplink-request.json
  fi
  binary=$adapter_binary
  if [[ $iteration == stock ]]; then binary=$stock_binary; fi
  active=true
  result=0
  CNI_COMMAND=ADD "$binary" < "$request" > "$work/$iteration-add.json" 2> "$work/$iteration-add.log" || result=$?
  printf '%s ADD exit=%s\n' "$iteration" "$result"
  if [[ $iteration != stock && $result != 0 ]]; then
    cat "$work/$iteration-add.json" "$work/$iteration-add.log" >&2
    exit 1
  fi
  if [[ $iteration == stock ]]; then
    # This pinned upstream waits for link state, fails, then rolls back the
    # unusable dpdk port before returning. Do not weaken its readiness check
    # simply to keep an ofport=-1 object around for our assertion.
    [[ $result != 0 ]]
    jq -e --arg rep "$representor" '.msg | contains("OF port " + $rep + " state is not up")' "$work/stock-add.json" >/dev/null
    grep -q 'type:dpdk' "$work/stock-add.log"
    if ovs-vsctl --timeout=5 iface-to-br "$representor" >/dev/null 2>&1; then
      echo 'stock failure did not roll back its port' >&2
      exit 1
    fi
    echo 'PASS: stock binary rejects the unusable dpdk port and rolls it back'
  else
    for attempt in {1..20}; do
      ofport=$(ovs-vsctl --timeout=5 --if-exists get Interface "$representor" ofport)
      [[ -n $ofport && $ofport != '[]' ]] && break
      sleep 0.2
    done
    ovs-vsctl --timeout=5 --columns=name,type,ofport,error list Interface "$representor" | tee "$work/$iteration-port.txt"
    [[ $result == 0 && $ofport =~ ^[0-9]+$ && $ofport -gt 0 ]]
    [[ $(ovs-vsctl get Interface "$representor" type) == system ]]
    [[ $(ovs-vsctl get Interface "$representor" error) == '[]' ]]
    [[ $(ovs-vsctl iface-to-br "$representor") == "$bridge" ]]
    ip -n "$namespace" -j link show dev "$CNI_IFNAME" > "$work/$iteration-link.json"
    jq -e --slurpfile original "$work/original-link.json" '.[0].ifindex == $original[0][0].ifindex' "$work/$iteration-link.json" >/dev/null
    if [[ $iteration == uplink* ]]; then
      jq -e '.[0].mtu == 1550' "$work/$iteration-link.json" >/dev/null
      ip -j link show dev "$representor" > "$work/$iteration-representor.json"
      jq -e '.[0].mtu == 1550' "$work/$iteration-representor.json" >/dev/null
      [[ $(ovs-vsctl get Interface "$representor" mtu_request) == 1550 ]]
    fi
    jq --slurpfile previous "$work/$iteration-add.json" '.prevResult=$previous[0]' "$request" > "$work/check.json"
    if ! CNI_COMMAND=CHECK "$binary" < "$work/check.json" > "$work/$iteration-check.json" 2> "$work/$iteration-check.log"; then
      checks_failed=true
      printf 'FAIL: %s CHECK (continuing packet/DEL diagnostics; overall result will fail)\n' "$iteration" >&2
      cat "$work/$iteration-check.json" >&2
    else
      echo "PASS: $iteration CHECK"
    fi
    ip netns exec "$namespace" ping -n -c 2 -W 2 198.18.254.1
    ping -n -c 2 -W 2 198.18.254.2
    if [[ $iteration == uplink* ]]; then
      # 1550-byte IPv4 packets prove capacity for 1500 + 50 on the carrier.
      # This is not a substitute for the real HBN/VXLAN two-host acceptance.
      ip netns exec "$namespace" ping -n -M do -s 1522 -c 2 -W 2 198.18.254.1
      ping -n -M do -s 1522 -c 2 -W 2 198.18.254.2
      echo "PASS: $iteration requested 1500, obtained 1550 on both SF ends, and carried 1550-byte DF packets"
    fi
    echo "PASS: $iteration attached the allocated SF; bidirectional packets crossed OVS"
    if [[ $pod_uid == disposable && $iteration == adapted ]]; then
      # Fault injection is confined to the owned VM, never a retained DPU.
      ovs-vsctl set Interface "$representor" type=dpdk
      broken=false
      for attempt in {1..30}; do
        if [[ $(ovs-vsctl get Interface "$representor" error) != '[]' ]]; then broken=true; break; fi
        sleep 0.2
      done
      [[ $broken == true ]]
      if CNI_COMMAND=CHECK "$binary" < "$work/check.json" > "$work/broken-check.json" 2> "$work/broken-check.log"; then
        echo 'broken runtime port falsely passed CHECK' >&2
        exit 1
      fi
      jq -e '.code != 0 and (.msg | length > 0)' "$work/broken-check.json" >/dev/null
      echo 'PASS: CHECK rejects the deliberately broken disposable port'
      ovs-vsctl set Interface "$representor" type=system
      recovered=false
      for attempt in {1..30}; do
        if [[ $(ovs-vsctl get Interface "$representor" error) == '[]' && $(ovs-vsctl get Interface "$representor" link_state) == up ]]; then recovered=true; break; fi
        sleep 0.2
      done
      [[ $recovered == true ]]
      CNI_COMMAND=CHECK "$binary" < "$work/check.json" > "$work/recovered-check.json" 2> "$work/recovered-check.log"
      echo 'PASS: CHECK succeeds again after restoring the disposable port'
    fi
  fi
  CNI_COMMAND=DEL "$binary" < "$request" > "$work/$iteration-del.json" 2> "$work/$iteration-del.log"
  active=false
  ip link show dev "$endpoint" >/dev/null
  if ovs-vsctl --timeout=5 iface-to-br "$representor" >/dev/null 2>&1; then
    echo 'DEL left its representor attached' >&2
    exit 1
  fi
  CNI_COMMAND=DEL "$binary" < "$request" > "$work/$iteration-del-again.json" 2> "$work/$iteration-del-again.log"
  echo "PASS: $iteration DEL returned the SF; repeated DEL succeeded"
done

# A device absent from the actual hardware bus must not be fabricated.
jq '.deviceID="mlx5_core.sf.999999"' "$work/request.json" > "$work/missing.json"
export CNI_CONTAINERID=$namespace-missing
if CNI_COMMAND=ADD "$adapter_binary" < "$work/missing.json" > "$work/missing-add.json" 2> "$work/missing-add.log"; then
  echo 'missing device falsely succeeded' >&2
  exit 1
fi
CNI_COMMAND=DEL "$adapter_binary" < "$work/missing.json" > "$work/missing-del.json" 2> "$work/missing-del.log"
echo 'PASS: missing device remains an upstream failure'
if [[ $checks_failed == true ]]; then
  echo 'FAIL: CNI CHECK remains unsuccessful; do not advance to image rollout' >&2
  exit 1
fi
echo 'PASS: focused CNI attachment acceptance slice'
