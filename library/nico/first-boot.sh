#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

trap 'printf "%s\n" "VM-NICO-CONTROL-PLANE/1 ERROR" >/dev/ttyS0' EXIT

/usr/local/libexec/vm-nico-configure-runtime
/usr/local/libexec/vm-nico-deps-first-boot
/usr/local/libexec/vm-nico-refresh-certificates

timeout --foreground 900 /snap/bin/microk8s kubectl rollout status \
  deployment/nico-api -n nico-system --timeout=900s
timeout --foreground 900 /snap/bin/microk8s kubectl rollout status \
  deployment/nico-rest-api -n nico-rest --timeout=900s

: >/run/vm-nico-control-plane-ready
printf "%s\n" "VM-NICO-CONTROL-PLANE/1 READY" >/dev/ttyS0
trap - EXIT
