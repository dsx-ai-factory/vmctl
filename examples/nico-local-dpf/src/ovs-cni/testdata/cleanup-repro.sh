#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run only in a disposable container with NET_ADMIN/SYS_ADMIN and namespace
# bind mounts allowed (Docker may need --security-opt apparmor=unconfined),
# iproute2,
# openvswitch-common and a native linked Go test binary passed as argument 1.
# Compile that binary with tags ovs_cni_linked,cni_cleanup_repro,no_openssl.
set -euo pipefail
[[ $# == 1 && -x $1 && -f /.dockerenv && ! -d /var/lib/kubelet ]]
work=$(mktemp -d /tmp/nico-cni-cleanup-repro.XXXXXXXX)
export NICO_CNI_REPRO_SOCKET=unix:$work/db.sock
ovsdb-tool create "$work/conf.db" /usr/share/openvswitch/vswitch.ovsschema
ovsdb-server "$work/conf.db" --remote="punix:$work/db.sock" \
  --pidfile="$work/ovsdb.pid" --unixctl="$work/ovsdb.ctl" --detach --no-chdir
vsctl() { ovs-vsctl --timeout=5 --no-wait --db="$NICO_CNI_REPRO_SOCKET" "$@"; }
vsctl init
vsctl add-br br-hbn
vsctl add-br br-sfc
unshare --net sleep 90 &
namespace_pid=$!
export NICO_CNI_REPRO_NETNS=/proc/$namespace_pid/ns/net
for attempt in {1..100}; do
  if [[ $(readlink "$NICO_CNI_REPRO_NETNS") != $(readlink /proc/self/ns/net) ]]; then break; fi
  sleep 0.02
done
[[ -e $NICO_CNI_REPRO_NETNS && $(readlink "$NICO_CNI_REPRO_NETNS") != $(readlink /proc/self/ns/net) ]]
ip link add sf35 type veth peer name pf0sf35
ip link set sf35 netns "$namespace_pid"
ip -j -d link show dev pf0sf35
# Seed the state a completed CNI attachment leaves. This is not a full ADD
# reproduction: no vswitchd, Multus, hardware driver, or device allocation runs.
vsctl add-port br-hbn pf0sf35 -- set Port pf0sf35 \
  external_ids:owner=ovs-cni.network.kubevirt.io \
  external_ids:contIface=p1_if external_ids:contNetns="$NICO_CNI_REPRO_NETNS"
vsctl add-port br-hbn pf0sf36 -- set Port pf0sf36 external_ids:owner=ovs-cni.network.kubevirt.io
kill -TERM "$namespace_pid"
namespace_result=0
wait "$namespace_pid" || namespace_result=$?
[[ $namespace_result == 143 ]]
for attempt in {1..100}; do
  [[ ! -e /sys/class/net/pf0sf35 ]] && break
  sleep 0.02
done
[[ ! -e /sys/class/net/pf0sf35 && ! -e $NICO_CNI_REPRO_NETNS ]]
echo 'CONFIRMED: namespace destruction removed the kernel veth representor'
vsctl port-to-br pf0sf35
echo 'CONFIRMED: its OVS Port row still belongs to br-hbn'
"$1" -test.v -test.timeout=60s -test.run 'TestRepro(DELAfterNamespaceLoss|NativeCrossBridgeReuse)$|TestSFNamespace|TestSFPortCrossBridgeReplacement'
