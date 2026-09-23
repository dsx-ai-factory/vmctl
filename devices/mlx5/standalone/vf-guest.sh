#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
pf=$(/usr/local/libexec/mlx5-standalone find-client)
pf=$(readlink -f "$pf")
readonly pf
case ${1:?expected enable, disable, host, or dpu} in
    enable)
        [[ $(cat "$pf/sriov_totalvfs") == 2 ]]
        printf '2\n' > "$pf/sriov_numvfs"
        [[ $(cat "$pf/sriov_numvfs") == 2 ]]
        deadline=$((SECONDS+60))
        for index in 0 1; do
            vf=$(readlink -f "$pf/virtfn$index")
            [[ $(readlink -f "$vf/physfn") == "$pf" ]]
            until [[ -L $vf/driver && -d $vf/net ]] && compgen -G "$vf/net/*" >/dev/null; do
                [[ $SECONDS -lt $deadline ]] || { dmesg; exit 1; }
                sleep 1
            done
            [[ $(basename "$(readlink -f "$vf/driver")") == mlx5_core ]]
            [[ $(cat "$vf/vendor") == 0x15b3 && $(cat "$vf/device") == 0x101e ]]
            printf 'MLX5_VF=%d PCI=%s DRIVER=mlx5_core\n' "$((index+1))" "${vf##*/}"
        done
        bdf=${pf##*/}
        lspci -nnk -s "${bdf%:*}:"
        ;;
    disable)
        printf '0\n' > "$pf/sriov_numvfs"
        [[ $(cat "$pf/sriov_numvfs") == 0 && ! -e $pf/virtfn0 && ! -e $pf/virtfn1 ]]
        for index in 1 2; do
            ip netns delete "mlx5-vf$index"
        done
        ;;
    host)
        for index in 1 2; do
            vf=$(readlink -f "$pf/virtfn$((index-1))")
            interfaces=("$vf"/net/*)
            [[ ${#interfaces[@]} == 1 && -d ${interfaces[0]} ]]
            interface=${interfaces[0]##*/}
            ip netns add "mlx5-vf$index"
            ip link set "$interface" netns "mlx5-vf$index"
            ip -n "mlx5-vf$index" link set lo up
            ip -n "mlx5-vf$index" address add 198.18.0.2/24 dev "$interface"
            ip -n "mlx5-vf$index" link set "$interface" up
            ip -n "mlx5-vf$index" -details link show dev "$interface"
            ip netns exec "mlx5-vf$index" ip route get 198.18.0.1
        done
        ;;
    dpu)
        for index in 1 2; do
            representor=$(/usr/local/libexec/mlx5-standalone native-port "$index")
            if [[ ! -d /sys/class/net/mlx5-up$index ]]; then
                ip netns add "mlx5-peer$index"
                ip link add "mlx5-up$index" type veth peer name eth0 netns "mlx5-peer$index"
                ip -n "mlx5-peer$index" address add 198.18.0.1/24 dev eth0
            fi
            ovs-vsctl --timeout=5 br-exists "br-mlx5-$index"
            ovs-vsctl --timeout=5 --may-exist add-port "br-mlx5-$index" "$representor"
            ovs-vsctl --timeout=5 --may-exist add-port "br-mlx5-$index" "mlx5-up$index"
            ip link set "$representor" up
            ip link set "mlx5-up$index" up
            ip link set "br-mlx5-$index" up
            ip -n "mlx5-peer$index" link set lo up
            ip -n "mlx5-peer$index" link set eth0 up
        done
        ;;
    counters)
        for index in 0 1 2; do
            namespace=mlx5-peer$index
            if [[ $index == 0 ]]; then namespace=mlx5-peer; fi
            rx=$(ip netns exec "$namespace" cat /sys/class/net/eth0/statistics/rx_packets)
            tx=$(ip netns exec "$namespace" cat /sys/class/net/eth0/statistics/tx_packets)
            printf 'DPU_FUNCTION=%d RX_PACKETS=%s TX_PACKETS=%s\n' "$index" "$rx" "$tx"
            [[ $rx -gt 10 && $tx -gt 10 ]]
        done
        ;;
    health)
        messages=$(dmesg)
        if grep -Eq 'Failed to get min RX wqes|RX timeout on channel' <<< "$messages"; then
            printf '%s\n' "$messages" >&2
            echo 'mlx5 receive queue startup required timeout recovery.' >&2
            exit 1
        fi
        printf 'MLX5_DRIVER_QUEUE_HEALTH_PASSED\n'
        ;;
    *) echo 'Unknown VF test stage.' >&2; exit 2 ;;
esac
