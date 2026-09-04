#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

if [ "$#" -ne 3 ]; then
  echo "usage: $0 SETUP_SCRIPT CORE_VALUES METALLB_CONFIG" >&2
  exit 2
fi

setup_script=$1
core_values=$2
metallb_config=$3
setup_attempts=${VM_NICO_PREREQUISITE_SETUP_ATTEMPTS:-3}
retry_seconds=${VM_NICO_PREREQUISITE_SETUP_RETRY_SECONDS:-5}

case "$setup_attempts" in
  ''|*[!0-9]*|0)
    echo "NICo prerequisite setup attempts must be a positive integer" >&2
    exit 2
    ;;
esac
case "$retry_seconds" in
  ''|*[!0-9]*)
    echo "NICo prerequisite setup retry delay must be a non-negative integer" >&2
    exit 2
    ;;
esac

attempt=1
while ! "$setup_script" -y --skip-dpf \
    --core-values "$core_values" \
    --metallb-config "$metallb_config" </dev/null; do
  if [ "$attempt" -ge "$setup_attempts" ]; then
    echo "NICo prerequisite setup failed after $attempt attempts" >&2
    exit 1
  fi

  echo "warning: NICo prerequisite setup failed (attempt $attempt/$setup_attempts); retrying in ${retry_seconds}s" >&2
  sleep "$retry_seconds"
  attempt=$((attempt + 1))
done
