#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

[ "$#" -ge 2 ] || {
  echo "usage: $0 MICROK8S ADDON..." >&2
  exit 2
}

microk8s=$1
shift
retry_delay=${VM_NICO_ADDON_RETRY_DELAY_SECONDS:-2}
case "$retry_delay" in
  *[!0-9]*|'') echo "VM_NICO_ADDON_RETRY_DELAY_SECONDS must be a non-negative integer" >&2; exit 2 ;;
esac

for addon in "$@"; do
  attempt=1
  while :; do
    if "$microk8s" enable "$addon"; then
      break
    else
      status=$?
    fi
    if [ "$attempt" -ge 5 ]; then
      echo "MicroK8s add-on $addon failed after $attempt attempts" >&2
      exit "$status"
    fi
    echo "warning: MicroK8s add-on $addon failed with status $status; retrying" >&2
    sleep "$retry_delay"
    attempt=$((attempt + 1))
  done
done
