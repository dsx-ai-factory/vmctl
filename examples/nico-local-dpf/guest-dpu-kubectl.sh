#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$(command -v vm || true)}

if [ "${1:-}" = --kubeconfig ]; then
  [ "$#" -ge 2 ] || {
    echo "--kubeconfig requires a value" >&2
    exit 2
  }
  shift 2
fi

exec "$VM_BIN" shell nico-local-dpf-nico -- \
  sudo /usr/local/libexec/nico-local-dpu-kubectl "$@"
