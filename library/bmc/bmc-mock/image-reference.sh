#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

if [ "$#" -ne 1 ]; then
  echo "usage: $0 REGISTRY_NAMESPACE" >&2
  exit 2
fi

registry_namespace=${1%/}
case "$registry_namespace" in
  *[!A-Za-z0-9._:/@-]*|'')
    echo "invalid bmc-mock registry namespace" >&2
    exit 2
    ;;
esac

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$script_dir/source.env"

case "$BMC_MOCK_UPSTREAM_COMMIT" in
  *[!0-9a-f]*|'') echo "invalid pinned bmc-mock commit" >&2; exit 1 ;;
esac
[ "${#BMC_MOCK_UPSTREAM_COMMIT}" -eq 40 ] || {
  echo "invalid pinned bmc-mock commit" >&2
  exit 1
}
case "$BMC_MOCK_DOWNSTREAM_REVISION" in
  *[!0-9]*|'') echo "invalid bmc-mock downstream revision" >&2; exit 1 ;;
esac

short_commit=$(printf '%s' "$BMC_MOCK_UPSTREAM_COMMIT" | cut -c1-12)
printf '%s/bmc-mock:nico-local-%s-vm%s\n' \
  "$registry_namespace" "$short_commit" "$BMC_MOCK_DOWNSTREAM_REVISION"
