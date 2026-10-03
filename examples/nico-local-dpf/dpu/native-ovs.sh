#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Native DOCA initializer; DPF retains ownership of service ports and flows.
set -euo pipefail
root=${NICO_NATIVE_ROOT:-}
fail() { echo "Native OVS initialization failed: $*" >&2; exit 1; }
vsctl() { ovs-vsctl --timeout=15 --no-wait "$@"; }
[[ -f $root/etc/nico-local-doca-on ]] || fail 'missing native canary marker'
for pci in 0000:03:00.0 0000:03:00.1; do
  mode=$(devlink dev eswitch show "pci/$pci")
  [[ $mode == *'mode switchdev'* ]] || fail "$pci is not in switchdev mode"
  mode=$(devlink dev param show "pci/$pci" name flow_steering_mode)
  [[ $mode == *'value dmfs'* ]] || fail "$pci does not use DMFS kernel steering"
done
for port in p0 p1; do ip link show dev "$port" >/dev/null; done
command=$(systemctl show ovs-vswitchd.service -p ExecStart --value)
[[ $command == *'path=/usr/sbin/ovs-vswitchd ;'* ]] || fail 'vendor ovs-vswitchd override is not selected'
proxy=$(systemctl show nico-local-ovsdb-proxy.service -p ExecStart --value)
[[ $proxy == *'/bin/mount --bind /run/openvswitch /run/nico-local-ovs'* ]] || fail 'native socket bind service is not selected'
if systemctl is-active --quiet nico-local-host-link.service; then fail 'software host-link service is active'; fi
# Match the stock CNI SF probe options on the shared physical device.
probe_options=dv_xmeta_en=4,dv_flow_en=2,probe_opt_en=1
# Startup-only changes require an explicit transition, never an automatic restart
# of a healthy forwarding process during an agent retry.
if systemctl is-active --quiet ovs-vswitchd.service; then
  for pair in doca-init=true dpdk-init=true hw-offload=true default-datapath-type=netdev hw-offload-ct-size=0 flow-limit=128; do
    key=${pair%%=*}; expected=${pair#*=}
    actual=$(ovs-vsctl --timeout=15 get Open_vSwitch . "other_config:$key")
    actual=${actual//\"/}
    [[ $actual == "$expected" ]] || fail "running vendor has different $key; explicit transition required"
  done
  for port in p0 p1 hostpf0; do
    case $port in p0|hostpf0) pci=0000:03:00.0;; p1) pci=0000:03:00.1;; esac
    expected="$pci,$probe_options"
    if [[ $port == hostpf0 ]]; then expected+=",representor=pf0vf65535"; fi
    actual=$(ovs-vsctl --timeout=15 get Interface "$port" options:dpdk-devargs)
    actual=${actual//\"/}
    [[ $actual == "$expected" ]] || fail "running vendor has different $port dpdk-devargs; explicit transition required"
  done
fi

pages=$(cat "$root/proc/sys/vm/nr_hugepages")
[[ $pages =~ ^[0-9]+$ ]] || fail 'invalid hugepage count'
if (( pages < 512 )); then sysctl -w vm.nr_hugepages=512 >/dev/null; fi
pages=$(cat "$root/proc/sys/vm/nr_hugepages")
[[ $pages =~ ^[0-9]+$ && $pages -ge 512 ]] || fail '512 hugepages could not be reserved'
# Preserve unrelated Mellanox settings and require a single existing setting.
conf=$root/etc/mellanox/mlnx-ovs.conf
count=$(grep -c '^OVS_DOCA=' "$conf" || [[ $? == 1 ]])
[[ $count == 1 ]] || fail 'expected one OVS_DOCA setting'
sed -i 's/^OVS_DOCA=.*/OVS_DOCA="yes"/' "$conf"
systemctl start ovsdb-server.service
systemctl start nico-local-ovsdb-proxy.service

vsctl set Open_vSwitch . other_config:doca-init=true other_config:dpdk-init=true other_config:hw-offload=true other_config:default-datapath-type=netdev other_config:hw-offload-ct-size=0 other_config:flow-limit=128
for bridge in br-sfc br-hbn; do
  vsctl --may-exist add-br "$bridge" -- set Bridge "$bridge" datapath_type=netdev fail_mode=secure
 done
for vf in {-1..13}; do
  if (( vf == -1 )); then bridge=br-vpc; patch=phost; else bridge=br-vf$vf; patch=pvf$vf; fi
  vsctl --may-exist add-br "$bridge" -- set Bridge "$bridge" datapath_type=netdev fail_mode=standalone
  vsctl br-set-external-id "$bridge" bridge-uplink "$patch"
done
for port in p0 p1; do
  case $port in p0) pci=0000:03:00.0;; p1) pci=0000:03:00.1;; esac
  vsctl --may-exist add-port br-sfc "$port" -- set Interface "$port" type=dpdk mtu_request=9100 "options:dpdk-devargs=$pci,$probe_options" -- set Port "$port" external_ids:dpf-type=physical
done
# Bind the real host PF representor before the vendor starts. The controller-
# qualified spelling triggers legacy DPDK matching/association failures.
# Keep the existing OVS port identity and any controller-owned external IDs.
vsctl --may-exist add-port br-vpc hostpf0 -- set Interface hostpf0 type=dpdk mtu_request=9100 "options:dpdk-devargs=0000:03:00.0,$probe_options,representor=pf0vf65535"
addresses=$(ip -4 -o address show dev oob_net0 scope global)
addresses=$(awk 'NF >= 4 {sub(/\/.*/, "", $4); print $4}' <<<"$addresses")
[[ -n $addresses ]] || fail 'missing global oob_net0 IPv4 address'
mapfile -t addresses <<<"$addresses"
[[ ${#addresses[@]} == 1 ]] || fail 'expected one global oob_net0 IPv4 address'
vsctl set Open_vSwitch . "external_ids:ovn-encap-ip=${addresses[0]}"
: > "$root/run/nico-native-ovs-configured"
if ! systemctl is-active --quiet ovs-vswitchd.service; then systemctl start ovs-vswitchd.service; fi
for bridge in br-sfc br-hbn br-vpc br-vf{0..13}; do ovs-vsctl --timeout=15 br-exists "$bridge"; done

# Bound startup readiness; ovsdb existence alone does not prove native probe.
for attempt in {1..15}; do
  ready=1
  for port in p0 p1 hostpf0; do
    ofport=$(ovs-vsctl --timeout=2 get Interface "$port" ofport)
    port_error=$(ovs-vsctl --timeout=2 get Interface "$port" error)
    port_ready=1
    [[ $ofport =~ ^[0-9]+$ ]] && (( ofport > 0 )) || port_ready=0
    [[ $port_error == '[]' || $port_error == '""' ]] || port_ready=0
    if (( port_ready == 0 )); then ready=0; last="$port ofport=$ofport error=$port_error"; fi
  done
  if (( ready == 1 )); then exit 0; fi
  if (( attempt < 15 )); then sleep 1; fi
done
fail "native ports did not become ready after 15 checks: $last"
