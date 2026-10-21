#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
old=${1:?usage: stage-upgrade-sources.sh old-archive current-archive destination}
current=${2:?current-archive is required}
destination=${3:?destination is required}
printf '%s  %s\n' \
    1e1dd5b889733bc81a965b6a75a12c846de6ef16ee13a71dbd0fd5f3408ccf02 "$old" \
    34d7c6568cc47459d9550411908ffec16d88f222fe75ad318cd0efbda4a1d58e "$current" | sha256sum -c -
install -d "$destination"
tar -xzf "$old" -C "$destination"
tar -xzf "$current" -C "$destination"
