#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

if [ "$#" -ne 4 ]; then
  echo "usage: $0 SETUP_SCRIPT CORE_VALUES METALLB_CONFIG PROVISIONING_MODE" >&2
  exit 2
fi

setup_script=$1
core_values=$2
metallb_config=$3
provisioning_mode=$4
setup_attempts=${VM_NICO_PREREQUISITE_SETUP_ATTEMPTS:-3}
retry_seconds=${VM_NICO_PREREQUISITE_SETUP_RETRY_SECONDS:-5}
network_diagnostics=${VM_NICO_NETWORK_DIAGNOSTICS_COMMAND:-/usr/local/libexec/vm-nico-record-network-state}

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
case "$provisioning_mode" in
  dpf|pxe) ;;
  *)
    echo "NICo provisioning mode must be dpf or pxe" >&2
    exit 2
    ;;
esac

# RMS is optional and its image is not included in this library image.
# Use the upstream installer option for both DPF and PXE provisioning.
setup_arguments=(-y --skip-rms)
if [ "$provisioning_mode" = pxe ]; then
  setup_arguments+=(--skip-dpf)
fi
setup_arguments+=(
  --core-values "$core_values"
  --metallb-config "$metallb_config"
)

attempt=1
while ! "$setup_script" "${setup_arguments[@]}" </dev/null; do
  # Capture port owners before any retry can change the partially installed
  # cluster. Kubernetes allocations are not necessarily visible in ss output.
  if ! sh "$network_diagnostics"; then
    echo 'warning: NICo network snapshot is incomplete; preserving installer failure' >&2
  fi
  if [ "$attempt" -ge "$setup_attempts" ]; then
    echo "NICo prerequisite setup failed after $attempt attempts" >&2
    exit 1
  fi

  echo "warning: NICo prerequisite setup failed (attempt $attempt/$setup_attempts); retrying in ${retry_seconds}s" >&2
  sleep "$retry_seconds"
  attempt=$((attempt + 1))
done
