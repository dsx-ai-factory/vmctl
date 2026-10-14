#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ $(uname -m) == aarch64 ]] || { echo 'DPF example requires a native ARM64 host.' >&2; exit 1; }
[[ -r /dev/kvm && -w /dev/kvm ]] || { echo 'DPF example requires accessible /dev/kvm.' >&2; exit 1; }
client=$(readlink -f "$(command -v vm)")
pid=$(systemctl --user show vm-daemon.service -p MainPID --value)
[[ $pid =~ ^[1-9][0-9]*$ ]] || { echo 'vm-daemon.service is not running.' >&2; exit 1; }
daemon=$(readlink -f "/proc/$pid/exe")
[[ $client == "$daemon" ]] || { printf 'vm client and daemon differ: %s / %s\n' "$client" "$daemon" >&2; exit 1; }
printf 'Using %s with native KVM\n' "$client"
