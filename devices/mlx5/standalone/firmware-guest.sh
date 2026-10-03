#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
case ${1:?expected snapshot or capacity} in
    snapshot)
        source /etc/mlx5-backend/nic.conf
        exec mlx5-backend query --bar "$MLX5_SERVER_BAR"
        ;;
    capacity)
        expected=${2:?expected effective VF count}
        [[ $expected =~ ^([0-9]|[12][0-9]|3[0-2])$ ]]
        pf=$(/usr/local/libexec/mlx5-standalone find-client)
        [[ $(cat "$pf/vendor") == 0x15b3 && $(cat "$pf/device") == 0xa2dc ]]
        actual=0
        if [[ -e $pf/sriov_totalvfs ]]; then actual=$(cat "$pf/sriov_totalvfs"); fi
        [[ $actual == "$expected" ]]
        if [[ $expected != 0 ]]; then
            printf '%s\n' "$expected" > "$pf/sriov_numvfs"
            deadline=$((SECONDS+60))
            for ((index=0; index<expected; index++)); do
                vf=$(readlink -f "$pf/virtfn$index")
                until [[ -L $vf/driver ]] && compgen -G "$vf/net/*" >/dev/null; do
                    [[ $SECONDS -lt $deadline ]] || { dmesg; exit 1; }
                    sleep 1
                done
                [[ $(basename "$(readlink -f "$vf/driver")") == mlx5_core ]]
            done
            [[ ! -e $pf/virtfn$expected ]]
            printf '0\n' > "$pf/sriov_numvfs"
        else
            [[ ! -e $pf/virtfn0 ]]
        fi
        printf 'MLX5_EFFECTIVE_VF_CAPACITY=%s\n' "$actual"
        ;;
    *) echo 'Unknown firmware assertion.' >&2; exit 2 ;;
esac
