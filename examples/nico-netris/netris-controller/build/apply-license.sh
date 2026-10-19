#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
# vm delivers host environment references into this root-owned runtime file.
if [[ -r /etc/vm/environment ]]; then
  source /etc/vm/environment
fi
export NETRIS_LICENSE_KEY=${NETRIS_LICENSE_KEY:-}
exec python3 /usr/local/libexec/netris/apply-license.py
