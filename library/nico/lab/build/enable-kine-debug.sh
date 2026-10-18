#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

args_file=${1:-/var/snap/microk8s/current/args/k8s-dqlite}
# MicroK8s 1.34 uses --log-level, not the older --debug flag. Keep this
# diagnostic setting in the final lab layer, leaving shared parents unchanged.
if grep -Eq '^--log-level(=|[[:space:]])' "$args_file"; then
  sed -i -E 's/^--log-level(=|[[:space:]]).*/--log-level=debug/' "$args_file"
else
  result=$?
  if [[ $result -ne 1 ]]; then
    exit "$result"
  fi
  printf '\n%s\n' '--log-level=debug' >>"$args_file"
fi
