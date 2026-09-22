#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
client() {
    local found= path
    for path in /sys/bus/pci/devices/*; do
        if [[ $(cat "$path/vendor") == 0x15b3 && $(cat "$path/device") == 0xa2d6 ]]; then
            [[ -z $found ]] || return 1
            found=$path
        fi
    done
    [[ -n $found ]]
    printf '%s\n' "$found"
}
case ${1:?stage required} in
    probe)
        pf=$(client)
        for attempt in 1 2 3; do
            printf '%s\n' "${pf##*/}" >/sys/bus/pci/drivers/mlx5_core/unbind
            if ! printf '%s\n' "${pf##*/}" >/sys/bus/pci/drivers/mlx5_core/bind; then
                dmesg | tail -70
                exit 1
            fi
            deadline=$((SECONDS+30))
            until compgen -G "$pf/net/*" >/dev/null; do
                [[ $SECONDS -lt $deadline ]]; sleep 1
            done
        done
        ;;
    configure)
        pf=$(client)
        [[ $(command -v mlxconfig) == /usr/local/sbin/mlxconfig ]]
        [[ $(command -v mlxprivhost) == /usr/local/sbin/mlxprivhost ]]
        [[ $(command -v flint) == /usr/local/bin/flint ]]
        flint -d /dev/mst/mt41692_pciconf0 q full | tee /var/tmp/mlx5-inventory
        grep -q 'Base MAC: 020000010002 1' /var/tmp/mlx5-inventory
        mlxconfig -d /dev/mst/mt41692_pciconf0 -y reset
        mlxprivhost -d /dev/mst/mt41692_pciconf0 p
        /usr/bin/mlxprivhost -d "${pf##*/}" q | tee /var/tmp/mlx5-mode
        grep -q PRIVILEGED /var/tmp/mlx5-mode
        mlxprivhost -d /dev/mst/mt41692_pciconf0 r \
            --disable_rshim --disable_tracer --disable_counter_rd --disable_port_owner
        mlxconfig -d /dev/mst/mt41692_pciconf0 -y --with_default set \
            PF_BAR2_ENABLE=0 PER_PF_NUM_SF=1 PF_TOTAL_SF=63 PF_SF_BAR_SIZE=10 \
            NUM_PF_MSIX_VALID=0 PF_NUM_PF_MSIX_VALID=1 PF_NUM_PF_MSIX=228 \
            INTERNAL_CPU_MODEL=1 INTERNAL_CPU_OFFLOAD_ENGINE=0 SRIOV_EN=1 \
            LAG_RESOURCE_ALLOCATION=1 NUM_OF_VFS=16 HIDE_PORT2_PF=True \
            NUM_OF_PF=1 LINK_TYPE_P1=ETH LINK_TYPE_P2=ETH
        if mlxconfig -d "${pf##*/}" -y set NUM_OF_VFS=1 PF_TOTAL_SF=128; then
            echo 'Unsupported board profile was accepted.' >&2; exit 1
        fi
        /usr/bin/mlxconfig -d "${pf##*/}" q NUM_OF_VFS | tee /var/tmp/mlx5-nvconfig
        grep -Eq 'NUM_OF_VFS[[:space:]]+16' /var/tmp/mlx5-nvconfig
        mlxconfig -d '/dev/mst/mt*_pciconf0' q INTERNAL_CPU_MODEL | tee /var/tmp/mlx5-cpu
        grep -q 'EMBEDDED_CPU(1)' /var/tmp/mlx5-cpu
        ;;
    pending|active)
        mlxfwreset -d /dev/mst/mt41692_pciconf0 s --json >/var/tmp/mlx5-reset.json
        python3 - "$1" <<'PYTHON'
import json, sys
with open('/var/tmp/mlx5-reset.json') as f:
    status = json.load(f)
pending = sys.argv[1] == 'pending'
assert status['reset_needed'] == pending, status
assert status['pending_nvconfig_parameters'] == (['NUM_OF_VFS'] if pending else []), status
print('Device reset status verified:', status)
PYTHON
        if [[ $1 == pending ]]; then
            if mlxfwreset -d /dev/mst/mt41692_pciconf0 -y reset >/var/tmp/mlx5-reset-error 2>&1; then
                echo 'Unperformed NIC reset was acknowledged.' >&2; exit 1
            fi
            grep -q 'NIC reset requires a host power cycle' /var/tmp/mlx5-reset-error
        fi
        ;;
    denied)
        pf=$(client)
        mlxprivhost -d "${pf##*/}" q | tee /var/tmp/mlx5-mode
        grep -q RESTRICTED /var/tmp/mlx5-mode
        if mlxconfig -d "${pf##*/}" -y set NUM_OF_VFS=1; then
            echo 'Restricted host changed firmware settings.' >&2; exit 1
        fi
        ;;
    host)
        pf=$(client)
        [[ $(cat "$pf/sriov_totalvfs") == 16 ]]
        printf '16\n' >"$pf/sriov_numvfs"
        for fn in 0 1 16; do
            path=$pf
            if (( fn > 0 )); then path=$(readlink -f "$pf/virtfn$((fn-1))"); fi
            deadline=$((SECONDS+60))
            until compgen -G "$path/net/*" >/dev/null; do
                [[ $SECONDS -lt $deadline ]]; sleep 1
            done
            [[ $(basename "$(readlink -f "$path/driver")") == mlx5_core ]]
            ports=("$path"/net/*)
            [[ ${#ports[@]} == 1 ]]
            port=${ports[0]##*/}
            ip netns add "host$fn"
            ip link set "$port" netns "host$fn"
            ip -n "host$fn" link set lo up
            ip -n "host$fn" link set "$port" up
            ip -n "host$fn" address add 198.18.0.2/24 dev "$port"
        done
        ;;
    dpu)
        test -f /run/nico-local-mlx5/ready
        for fn in 0 1 16; do
            bridge=br-vf$((fn-1))
            if (( fn == 0 )); then bridge=br-vpc; fi
            [[ $(ovs-vsctl port-to-br "mlx5h$fn") == "$bridge" ]]
            ip netns add "peer$fn"
            ip link add "test$fn" type veth peer name eth0 netns "peer$fn"
            # Userspace OVS receives Ethernet frames without veth's partial
            # checksum/GSO metadata. Match the software SF transport boundary.
            ethtool -K "test$fn" tx off gro off gso off tso off
            ip netns exec "peer$fn" ethtool -K eth0 tx off gro off gso off tso off
            ip link set "test$fn" up
            ip -n "peer$fn" link set lo up
            ip -n "peer$fn" link set eth0 up
            ip -n "peer$fn" address add 198.18.0.1/24 dev eth0
            ovs-vsctl add-port "$bridge" "test$fn" -- set interface "test$fn" type=system mtu_request=1500
        done
        ;;
    serve)
        for fn in 0 1 16; do
            systemd-run --unit "mlx5-dpf-tcp-$fn" --collect \
                ip netns exec "peer$fn" python3 /var/tmp/mlx5-dpf-traffic.py serve 198.18.0.1
        done
        ;;
    traffic)
        for fn in 0 1 16; do
            ip netns exec "host$fn" ping -c 3 -W 3 198.18.0.1
            ip netns exec "host$fn" python3 /var/tmp/mlx5-dpf-traffic.py test 198.18.0.1
        done
        ;;
    isolated)
        ip netns exec host0 ping -c 2 -W 2 198.18.0.1
        ip netns exec host1 ping -c 2 -W 2 198.18.0.1
        if ip netns exec host16 ping -c 2 -W 2 198.18.0.1; then
            echo 'VF15 bypassed its DPU forwarding path.' >&2; exit 1
        fi
        ;;
    *) echo 'Unknown test stage.' >&2; exit 2 ;;
esac
