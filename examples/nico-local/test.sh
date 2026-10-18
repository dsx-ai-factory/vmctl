#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

[ "$#" -le 1 ] || {
  echo "usage: $0 [NICO_VERSION]" >&2
  exit 2
}

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$(command -v vm || true)}
export VM_BIN
. "$example_dir/progress.sh"

for focused_test in "$example_dir"/tests/*/test.sh; do
  [ -f "$focused_test" ] || continue
  bash "$focused_test"
done

trap 'exit 130' INT
trap 'exit 143' TERM

VM_BIN="$VM_BIN" "$example_dir/run.sh" "$@"
NICO_LOCAL_OVS_CNI_IMAGE=$(timeout --kill-after=5s 30s "$VM_BIN" shell nico-local-dpf-nico -- \
  cat /usr/share/nico-local/ovs-cni/cni-cluster.ref)
export NICO_LOCAL_OVS_CNI_IMAGE
VM_BIN="$VM_BIN" \
KUBECTL_BIN="$example_dir/guest-kubectl.sh" KUBECONFIG=/dev/null \
  "$example_dir/verify.sh"
VM_BIN="$VM_BIN" "$example_dir/verify-firmware.sh"
VM_BIN="$VM_BIN" "$example_dir/verify-dpf.sh"
VM_BIN="$VM_BIN" "$example_dir/verify-flint.sh"
VM_BIN="$VM_BIN" bash "$example_dir/verify-installer-media.sh" 1
VM_BIN="$VM_BIN" "$example_dir/verify-power-control.sh" 1 dpu
VM_BIN="$VM_BIN" bash "$example_dir/verify-installer-media.sh" 1
VM_BIN="$VM_BIN" "$example_dir/verify-dpf.sh"
VM_BIN="$VM_BIN" nico_timed_stage host-to-host-network "$example_dir/verify-tenant.sh"
VM_BIN="$VM_BIN" "$example_dir/verify-control-plane-restart.sh"
VM_BIN="$VM_BIN" "$example_dir/verify-dpf.sh"
VM_BIN="$VM_BIN" "$example_dir/verify-flint.sh"

echo "NICo firmware policy, PXE OS install, DPF node/service scheduling, tenant traffic, Redfish power, certificate portability, and restart recovery passed end to end."
