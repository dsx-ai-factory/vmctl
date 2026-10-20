#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
# SPDX-License-Identifier: Apache-2.0
set -eu
assets=${NICO_NETRIS_STARTUP_BIN:-/usr/local/libexec}
export VM_NICO_CONFIGURE_RUNTIME_COMMAND="$assets/nico-netris-configure-runtime"
export NICO_LOCAL_PREPARE_CONTROL_PLANE_COMMAND="$assets/nico-netris-prepare-control-plane"
exec "$assets/nico-netris-base-first-boot"
