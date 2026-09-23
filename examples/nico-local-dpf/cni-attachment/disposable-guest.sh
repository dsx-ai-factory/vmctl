#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ ${CNI_DISPOSABLE:-} == 1 && $EUID == 0 ]] || {
  echo 'Only run through disposable.sh in its owned VM.' >&2
  exit 1
}
payload=/opt/nico-cni-disposable
[[ ! -d /var/lib/kubelet && ! -e /run/nico-cni-disposable-work ]]
install -d -m 0755 "$payload/results"
cd "$payload"
printf '%s  %s\n' \
  f6a3bb212ff263a0ce7e0b40f190a6767d8c70707c6c814812271fdaa994b455 ovs-upstream \
  895ef6c5457b5061f4f8c7cb5549062d18ffef01a20d7ea312352e55f4673453 static | sha256sum -c -
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y --no-install-recommends jq iproute2 iputils-ping curl ca-certificates kmod
if [[ -f $payload/cni-image.tar.gz ]]; then apt-get install -y --no-install-recommends podman; fi
# Same pinned package installer as the example DPU image, not distro OVS.
bash "$payload/install-doca-openvswitch.sh"
systemctl start openvswitch-switch
ovs-vsctl --timeout=10 set Open_vSwitch . other_config:default-datapath-type=netdev other_config:hw-offload=false
[[ -z $(ovs-vsctl --timeout=10 list-br) ]]
ovs-vswitchd --version | tee "$payload/results/ovs-version.txt"
dpkg-query -W doca-openvswitch-switch iproute2 | tee "$payload/results/packages.txt"
install -d -m 0755 /opt/cni/bin
install -m 0755 "$payload/ovs-upstream" /opt/cni/bin/ovs
install -m 0755 "$payload/static" /opt/cni/bin/static
if [[ -f $payload/cni-image.tar.gz ]]; then
  source "$payload/image-install.sh"
  install_packaged_cni "$payload"
fi

# Whole-VM hardware isolation: management remains untouched. Both p0 and the
# SF representor stay in this VM's root network namespace for their lifetime.
modprobe mlx5_core
modprobe ib_uverbs
ip link add p0 type veth peer name fabric-peer
ip link set p0 up
ip link set fabric-peer up
env DPU_FACTORY_MAC=02:00:00:cc:00:01 DPU_SERIAL=CNI-DISPOSABLE \
  "$payload/hardware-init"
# Use the first SF because this empty VM's first RXE uverbs index is zero.
"$payload/mlnx-sf" --action create --device 0000:03:00.0 --sfnum 0
rdma link show | tee "$payload/results/rdma-before.txt"

work=$(mktemp -d /tmp/nico-cni-attachment.XXXXXXXX)
cp /etc/machine-id "$work/disposable-machine-id"
printf '%s\n' "$work" > /run/nico-cni-disposable-work
install -m 0755 "$payload/ovs" "$work/ovs"
install -m 0644 "$payload/guest.sh" "$payload/ownership.sh" "$work/"
result=0
timeout --signal=TERM --kill-after=20s 150s bash "$work/guest.sh" "$work" disposable mlx5_core.sf.0 || result=$?
cp -a "$work/." "$payload/results/"
sha256sum "$payload/ovs-upstream" | tee "$payload/results/upstream-after.txt"
sha256sum /opt/cni/bin/ovs | tee "$payload/results/installed-after.txt"
if [[ ! -f $work/sf-returned ]]; then echo 'SF cleanup was incomplete' >&2; result=1; fi
if [[ -n $(ovs-vsctl --timeout=10 list-br) || -n $(ip netns list) ]]; then
  echo 'test network objects remain' >&2
  result=1
fi
exit "$result"
