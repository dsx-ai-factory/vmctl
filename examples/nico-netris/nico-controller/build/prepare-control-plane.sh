#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
# SPDX-License-Identifier: Apache-2.0
set -eu
python3 "${NICO_NETRIS_STARTUP_BIN:-/usr/local/libexec}/nico-netris-startup.py" prepare
exec "${NICO_NETRIS_ATTACH_COMMAND:-/usr/share/nico-local/attach-nico.sh}" "$@"
