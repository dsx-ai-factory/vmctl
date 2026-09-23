#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
case ${1:?expected host, dpu, host-mtu, dpu-mtu, or counters} in
    host-mtu|dpu-mtu)
        mtu=${2:?expected MTU}
        [[ $mtu == 1500 || $mtu == 9216 ]]
        if [[ $1 == host-mtu ]]; then
            pf=$(/usr/local/libexec/mlx5-standalone find-client)
            functions=("$pf"/net/*)
            [[ ${#functions[@]} == 1 && -d ${functions[0]} ]]
            ip link set "${functions[0]##*/}" mtu "$mtu"
        else
            representor=$(/usr/local/libexec/mlx5-standalone native-port 0)
            for interface in "$representor" mlx5d0 mlx5-uplink br-mlx5; do
                ip link set "$interface" mtu "$mtu"
            done
            ip -n mlx5-peer link set eth0 mtu "$mtu"
        fi
        ;;
    host)
        uname -r
        modinfo -F vermagic mlx5_core
        sha256sum "$(modinfo -F filename mlx5_core)"
        pf=$(/usr/local/libexec/mlx5-standalone find-client)
        functions=("$pf"/net/*)
        [[ ${#functions[@]} == 1 && -d ${functions[0]} ]]
        interface=${functions[0]##*/}
        [[ $(basename "$(readlink -f "/sys/class/net/$interface/device/driver")") == mlx5_core ]]
        ip address add 198.18.0.2/24 dev "$interface"
        ip link set "$interface" up
        ip -details link show dev "$interface"
        ip route get 198.18.0.1
        printf 'MLX5_HOST_INTERFACE=%s\n' "$interface"
        ;;
    dpu)
        /usr/local/libexec/mlx5-standalone native-prepare
        representor=$(/usr/local/libexec/mlx5-standalone native-port 0)
        [[ -d /sys/class/net/mlx5d0 ]]
        ip netns add mlx5-peer
        ip link add mlx5-uplink type veth peer name eth0 netns mlx5-peer
        ovs-vsctl --timeout=5 br-exists br-mlx5
        ovs-vsctl --timeout=5 --may-exist add-port br-mlx5 "$representor"
        ovs-vsctl --timeout=5 --may-exist add-port br-mlx5 mlx5-uplink
        ip link set "$representor" up
        ip link set mlx5-uplink up
        ip link set br-mlx5 up
        ip netns exec mlx5-peer ip link set lo up
        ip netns exec mlx5-peer ip link set eth0 up
        ip netns exec mlx5-peer ip address add 198.18.0.1/24 dev eth0
        ovs-vsctl --timeout=5 list-ports br-mlx5
        ;;
    counters)
        # Namespace endpoint counters observe actual delivered traffic;
        # hardware representor counters are outside the implemented subset.
        ip netns exec mlx5-peer sh -ec '
            rx=$(cat /sys/class/net/eth0/statistics/rx_packets)
            tx=$(cat /sys/class/net/eth0/statistics/tx_packets)
            printf "DPU_PEER_RX_PACKETS=%s DPU_PEER_TX_PACKETS=%s\n" "$rx" "$tx"
            test "$rx" -gt 10 && test "$tx" -gt 10
        '
        ;;
    *) echo 'Expected host, dpu, host-mtu, dpu-mtu, or counters.' >&2; exit 2 ;;
esac
