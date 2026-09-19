#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

find_function() {
    local vendor=$1 product=$2 found='' path
    for path in /sys/bus/pci/devices/*; do
        if [[ $(cat "$path/vendor") == "$vendor" && $(cat "$path/device") == "$product" ]]; then
            [[ -z $found ]] || { echo 'Multiple matching PCI functions.' >&2; return 1; }
            found=$path
        fi
    done
    [[ -n $found ]] || { echo 'Expected PCI function is missing.' >&2; return 1; }
    printf '%s\n' "$found"
}

enable_function() {
    if [[ $(cat "$1/enable") == 0 ]]; then
        printf '1\n' > "$1/enable"
    fi
}

command=${1:?expected install, client, or enable-server}
shift
case "$command" in
    client)
        client=$(find_function 0x15b3 0xa2d6)
        enable_function "$client"
        exec /usr/local/bin/mlx5-control "$@" --bar "$client/resource1"
        ;;
    enable-server)
        server=$(find_function 0x1234 0x11f2)
        [[ ${1:?expected configured server BAR} == "$server/resource0" ]]
        enable_function "$server"
        ;;
    install)
        role=${1:?expected host or dpu}
        [[ $role == host || $role == dpu ]]
        client=$(find_function 0x15b3 0xa2d6)
        [[ $(stat -c %s "$client/resource0") == 1048576 ]]
        [[ $(stat -c %s "$client/resource1") == 4096 ]]
        install -d /usr/local/libexec
        install -m 0755 /tmp/mlx5-standalone /usr/local/libexec/mlx5-standalone
        install -m 0755 /tmp/mlx5-control /usr/local/bin/mlx5-control
        printf '%s client: %s (15b3:a2d6, firmware BAR0, control BAR1)\n' "$role" "$client"
        if [[ $role == host ]]; then
            for path in /sys/bus/pci/devices/*; do
                if [[ $(cat "$path/vendor") == 0x1234 && $(cat "$path/device") == 0x11f2 ]]; then
                    echo 'Host unexpectedly has a server attachment.' >&2
                    exit 1
                fi
            done
            exit 0
        fi
        server=$(find_function 0x1234 0x11f2)
        [[ $server != "$client" && $(stat -c %s "$server/resource0") == 4096 ]]
        printf 'dpu server: %s (1234:11f2, control BAR0)\n' "$server"
        install -m 0755 /tmp/mlx5-backend /usr/local/bin/mlx5-backend
        install -m 0644 /tmp/mlx5-backend@.service /etc/systemd/system/mlx5-backend@.service
        install -d -m 0700 /var/lib/mlx5-backend/nic /etc/mlx5-backend
        printf 'MLX5_SERVER_BAR=%s/resource0\nMLX5_PACKET_BAR=%s/resource1\n' "$server" "$server" > /etc/mlx5-backend/nic.conf
        install -d /etc/systemd/system/mlx5-backend@nic.service.d
        cat > /etc/systemd/system/mlx5-backend@nic.service.d/standalone.conf <<'UNIT'
[Service]
ExecStartPre=/usr/local/libexec/mlx5-standalone enable-server ${MLX5_SERVER_BAR}
ExecStart=
ExecStart=/usr/local/bin/mlx5-backend serve --state /var/lib/mlx5-backend/nic/firmware.db --bar ${MLX5_SERVER_BAR} --packet-bar ${MLX5_PACKET_BAR}
UNIT
        mlx5-backend init --state /var/lib/mlx5-backend/nic/firmware.db --mode zero-trust
        systemctl daemon-reload
        systemctl enable --now mlx5-backend@nic.service
        systemctl is-active mlx5-backend@nic.service
        ;;
    *) echo 'Expected install, client, or enable-server.' >&2; exit 2 ;;
esac
