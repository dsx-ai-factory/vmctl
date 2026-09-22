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
            for interface in mlx5h0 mlx5d0 mlx5-uplink br-mlx5; do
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
        [[ -d /sys/class/net/mlx5h0 && -d /sys/class/net/mlx5d0 ]]
        ip netns add mlx5-peer
        ip link add mlx5-uplink type veth peer name eth0 netns mlx5-peer
        [[ -d /sys/class/net/br-mlx5/bridge ]]
        ip link set mlx5h0 master br-mlx5
        ip link set mlx5-uplink master br-mlx5
        ip link set mlx5h0 up
        ip link set mlx5-uplink up
        ip link set br-mlx5 up
        ip netns exec mlx5-peer ip link set lo up
        ip netns exec mlx5-peer ip link set eth0 up
        ip netns exec mlx5-peer ip address add 198.18.0.1/24 dev eth0
        bridge link show master br-mlx5
        ;;
    counters)
        printf 'DPU_TAP_RX_PACKETS=%s DPU_TAP_TX_PACKETS=%s\n' \
            "$(cat /sys/class/net/mlx5h0/statistics/rx_packets)" \
            "$(cat /sys/class/net/mlx5h0/statistics/tx_packets)"
        [[ $(cat /sys/class/net/mlx5h0/statistics/rx_packets) -gt 10 ]]
        [[ $(cat /sys/class/net/mlx5h0/statistics/tx_packets) -gt 10 ]]
        ;;
    *) echo 'Expected host, dpu, host-mtu, dpu-mtu, or counters.' >&2; exit 2 ;;
esac
