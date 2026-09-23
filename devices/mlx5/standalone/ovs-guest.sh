#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Switch the already-tested standalone Linux bridge policy to OVS. Existing
# namespace uplinks and addressing are OS policy and remain in place.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
if [[ $# == 1 ]]; then
    packages=("$1"/*.deb)
    [[ -f ${packages[0]} ]]
    # --no-download also disables acquisition from explicit local .deb paths.
    # Put the packages where APT verifies cached archives against its indexes.
    install -m 0644 "${packages[@]}" /var/cache/apt/archives/
    apt-get -o DPkg::Lock::Timeout=120 --no-download install -y openvswitch-switch
else
    apt-get -o DPkg::Lock::Timeout=120 update
    apt-get -o DPkg::Lock::Timeout=120 install -y openvswitch-switch
fi
systemctl enable --now openvswitch-switch
systemctl stop mlx5-backend@nic.service
for bridge in br-mlx5 br-mlx5-1 br-mlx5-2; do
    [[ -d /sys/class/net/$bridge/bridge ]]
    ip link delete "$bridge" type bridge
done
cat > /etc/systemd/system/mlx5-backend@nic.service.d/ovs.conf <<'UNIT'
[Service]
ExecStart=
ExecStart=/usr/local/bin/mlx5-backend agent --bar ${MLX5_SERVER_BAR} --packet-bar ${MLX5_PACKET_BAR} --networking ovs
UNIT
# This override must sort after standalone.conf.
mv /etc/systemd/system/mlx5-backend@nic.service.d/ovs.conf /etc/systemd/system/mlx5-backend@nic.service.d/zz-ovs.conf
systemctl daemon-reload
systemctl start mlx5-backend@nic.service
deadline=$((SECONDS+30))
for index in 0 1 2; do
    bridge=br-mlx5-$index
    uplink=mlx5-up$index
    if [[ $index == 0 ]]; then bridge=br-mlx5; uplink=mlx5-uplink; fi
    until [[ $(ovs-vsctl --timeout=5 port-to-br "mlx5h$index" 2>/dev/null) == "$bridge" ]]; do
        [[ $SECONDS -lt $deadline ]] || { journalctl -u mlx5-backend@nic.service --no-pager -n 30; exit 1; }
        sleep 1
    done
    representor=$(/usr/local/libexec/mlx5-standalone native-port "$index")
    ovs-vsctl --timeout=5 --may-exist add-port "$bridge" "$representor"
    ip link set "$representor" up
    ovs-vsctl --timeout=5 --may-exist add-port "$bridge" "$uplink"
    ip link set "$uplink" up
done
ovs-vsctl show
