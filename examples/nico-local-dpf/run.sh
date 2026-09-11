#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -le 1 ]] || {
  echo "usage: $0 [NICO_VERSION]" >&2
  exit 2
}

example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
: "${NICO_LOCAL_OVS_CNI_ARTIFACTS:?Set the directory produced by cni-image/build-image.sh}"
for file in cni-image.tar.gz cni-image.id cni-image.ref; do
  [[ -s $NICO_LOCAL_OVS_CNI_ARTIFACTS/$file ]] || {
    echo "missing CNI build artifact: $NICO_LOCAL_OVS_CNI_ARTIFACTS/$file" >&2; exit 1;
  }
done

"$example_dir/prepare.sh" "$@"
bash "$example_dir/install-ovs-cni.sh" "$NICO_LOCAL_OVS_CNI_ARTIFACTS"
export NICO_LOCAL_OVS_CNI_IMAGE
NICO_LOCAL_OVS_CNI_IMAGE=$(<"$NICO_LOCAL_OVS_CNI_ARTIFACTS/cni-cluster.ref")
"$example_dir/enroll.sh"
"$example_dir/provision-dpf.sh"
"$example_dir/verify-dpf.sh"
"$example_dir/configure-tenant.sh"
