#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

[ "$#" -eq 0 ] || {
  echo "usage: $0" >&2
  exit 2
}

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
dpu_image_name=${NICO_LOCAL_DPU_OS_IMAGE:-nico-local/dpu-os}
control_plane=nico-local-nico

input_dir=${NICO_LOCAL_INPUT_DIR:-$STATE_DIR/nico-local-inputs}
install -d -m 0700 "$input_dir"
dpu_export=$(mktemp "$input_dir/.dpu-image.XXXXXX.vmi")
cleanup() {
  status=$?
  trap - EXIT HUP INT TERM
  case "$dpu_export" in
    "$input_dir"/.dpu-image.*.vmi) rm -f -- "$dpu_export" ;;
    *) echo "refusing unsafe DPU export cleanup: $dpu_export" >&2 ;;
  esac
  exit "$status"
}
trap cleanup EXIT HUP INT TERM

"$VM_BIN" --state-dir "$STATE_DIR" image export \
  "$dpu_image_name" --output "$dpu_export" >/dev/null
"$VM_BIN" --state-dir "$STATE_DIR" shell "$control_plane" -- \
  sudo /usr/local/libexec/nico-local-build-pxe-artifacts - <"$dpu_export"

trap - EXIT HUP INT TERM
cleanup
