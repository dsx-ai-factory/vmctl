#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# OOM kills are kernel messages. Scanning every service's journal can exceed
# the native three-second health-check deadline on an emulated DPU.
if ! journal=$(nsenter --target 1 --mount journalctl --dmesg --boot \
    --since "5 minutes ago" --no-pager --output=cat); then
    echo "Cannot read the kernel journal for the OVS OOM check" >&2
    exit 2
fi

while IFS= read -r line; do
    case "$line" in
        *"Out of memory: Killed process"*ovs-vswitchd*|*"Out of memory: Killed process"*ovsdb-server*)
            echo "OVS process was killed by OOM in the last 5 minutes"
            exit 1
            ;;
    esac
done <<<"$journal"
exit 0
