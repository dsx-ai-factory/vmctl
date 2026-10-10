#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
case ${1:?expected host, dpu, or cleanup} in
    host)
        pf=$(/usr/local/libexec/mlx5-standalone find-client)
        [[ $(cat "$pf/sriov_totalvfs") == 32 ]]
        printf '32\n' > "$pf/sriov_numvfs"
        for function in 1 32; do
            vf=$(readlink -f "$pf/virtfn$((function-1))")
            deadline=$((SECONDS+60))
            until compgen -G "$vf/net/*" >/dev/null; do
                [[ $SECONDS -lt $deadline ]] || { dmesg; exit 1; }
                sleep 1
            done
            [[ $(basename "$(readlink -f "$vf/driver")") == mlx5_core ]]
            interfaces=("$vf"/net/*)
            [[ ${#interfaces[@]} == 1 ]]
            interface=${interfaces[0]##*/}
            ip netns add "capacity-host-$function"
            ip link set "$interface" netns "capacity-host-$function"
            ip -n "capacity-host-$function" link set lo up
            ip -n "capacity-host-$function" address add 198.18.16.2/24 dev "$interface"
            ip -n "capacity-host-$function" link set "$interface" up
        done
        ;;
    dpu)
        /usr/local/libexec/mlx5-standalone native-prepare
        for function in 1 32; do
            representor=$(/usr/local/libexec/mlx5-standalone native-port "$function")
            ovs-vsctl --timeout=5 br-exists "br-mlx5-$function"
            ovs-vsctl --timeout=5 --may-exist add-port "br-mlx5-$function" "$representor"
            ip link set "$representor" up
            ip netns add "capacity-dpu-$function"
            ip link add "capacity$function" type veth peer name eth0 netns "capacity-dpu-$function"
            ovs-vsctl --timeout=5 --may-exist add-port "br-mlx5-$function" "capacity$function"
            ip link set "capacity$function" up
            ip -n "capacity-dpu-$function" link set lo up
            ip -n "capacity-dpu-$function" link set eth0 up
            ip -n "capacity-dpu-$function" address add 198.18.16.1/24 dev eth0
        done
        ;;
    cleanup)
        for function in 1 32; do
            ovs-vsctl --timeout=5 --if-exists del-port "capacity$function"
            if [[ -e /run/netns/capacity-dpu-$function ]]; then
                ip netns delete "capacity-dpu-$function"
            fi
        done
        [[ ! -e /sys/class/net/mlx5h32 ]]
        ;;
    *) echo 'Unknown capacity test stage.' >&2; exit 2 ;;
esac
