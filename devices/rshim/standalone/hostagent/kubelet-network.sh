#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Called by the installer before first boot. The fixture's admin MACs identify
# each board independently of interface enumeration or its private NAT address.
rshim_install_kubelet_network() {
    local root=$1 net=$2 node_ip= candidate= address=
    for address in "$net"/*/address; do
        [ -f "$address" ] || continue
        candidate=
        case "$(cat "$address")" in
            02:00:00:01:00:03) candidate=192.168.50.21 ;;
            02:00:00:02:00:03) candidate=192.168.50.22 ;;
        esac
        [ -n "$candidate" ] || continue
        if [ -n "$node_ip" ]; then
            echo 'RShim fixture has multiple DPU admin interfaces.' >&2
            return 1
        fi
        node_ip=$candidate
    done
    if [ -z "$node_ip" ]; then
        echo 'RShim fixture DPU admin interface is missing.' >&2
        return 1
    fi
    mkdir -p "$root/etc" || return
    printf 'KUBELET_EXTRA_ARGS="--node-ip=%s"\n' "$node_ip" >"$root/etc/rshim-kubelet.env" || return
    chmod 0644 "$root/etc/rshim-kubelet.env"
}
