#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
# SPDX-License-Identifier: Apache-2.0
set -eu
set -a
. "${VM_NICO_ENVIRONMENT_FILE:-/etc/vm/environment}"
set +a
"${NICO_NETRIS_BASE_RUNTIME:-/usr/local/libexec/vm-nico-configure-runtime}"
exec python3 "${NICO_NETRIS_STARTUP_BIN:-/usr/local/libexec}/nico-netris-startup.py" runtime
