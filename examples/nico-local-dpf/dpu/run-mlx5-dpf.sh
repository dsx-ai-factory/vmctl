#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
server=
for path in /sys/bus/pci/devices/*; do
    if [[ $(cat "$path/vendor") == 0x1234 && $(cat "$path/device") == 0x11f2 ]]; then
        [[ -z $server ]] || { echo 'Multiple mlx5 server attachments found.' >&2; exit 1; }
        server=$path
    fi
done
[[ -n $server ]] || { echo 'The mlx5 server attachment is missing.' >&2; exit 1; }
if [[ $(cat "$server/enable") == 0 ]]; then
    printf '1\n' >"$server/enable"
fi
modprobe uio_pci_generic
exec /usr/local/libexec/nico-local-mlx5-dpf agent \
    --bar "$server/resource0" --packet-bar "$server/resource1" \
    --ready-file /run/nico-local-mlx5/ready
