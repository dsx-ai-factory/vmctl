#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -le 1 ]] || {
  echo "usage: $0 [NICO_VERSION]" >&2
  exit 2
}

example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
"$example_dir/prepare.sh" "$@"
export NICO_LOCAL_OVS_CNI_IMAGE
NICO_LOCAL_OVS_CNI_IMAGE=$("${VM_BIN:-vm}" shell nico-local-dpf-nico -- \
  cat /usr/share/nico-local/ovs-cni/cni-cluster.ref)
"$example_dir/enroll.sh"
"$example_dir/provision-dpf.sh"
"$example_dir/verify-dpf.sh"
"$example_dir/configure-tenant.sh"
