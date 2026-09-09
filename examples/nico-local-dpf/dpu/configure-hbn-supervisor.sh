#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu
config=${1:?HBN supervisor configuration path is required}
# With hostPID, Supervisor is no longer PID 1. python-daemon consequently
# detaches NVUE, and Supervisor starts duplicate instances against one store.
sed -i 's|^command = /usr/bin/python3 /usr/sbin/nvued --daemon$|command = /usr/bin/python3 /usr/sbin/nvued|' "$config"
grep -Fqx 'command = /usr/bin/python3 /usr/sbin/nvued' "$config"
