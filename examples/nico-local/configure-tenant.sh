#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
. "$example_dir/topology.sh"
. "$example_dir/host-platform.sh"
nico_local_select_host_platform
repo_root=$(cd -- "$example_dir/../.." && pwd)

# Install the return path before instance allocation can trigger PXE.
python3 "$example_dir/configure-service-uplink.py"
python3 "$example_dir/configure-service-bgp.py"
python3 "$example_dir/verify-service-bgp.py"
. "$example_dir/progress.sh"
nico_timed_stage admin-route-readiness python3 "$example_dir/verify-admin-routes.py"

"$example_dir/get-token.sh" |
  NICO_REST_TOKEN_FILE=- \
  NICO_REST_TOKEN_COMMAND="$example_dir/get-token.sh" \
  NICO_LOCAL_REST_API=${NICO_LOCAL_REST_API:-http://127.0.0.1:18388/v2/org/ncx/nico} \
  NICO_LOCAL_MACHINE_PREFIX=nico-local-dpf \
  NICO_LOCAL_VPC_WAIT_SECONDS=${NICO_LOCAL_VPC_WAIT_SECONDS:-1800} \
  NICO_LOCAL_VERIFY_UNALLOCATED_HOST=false \
  NICO_LOCAL_OPERATING_SYSTEM_NAME=nico-local-ubuntu \
  NICO_LOCAL_VPC_NAME=nico-local-dpf-two-hosts \
  NICO_LOCAL_VPC_PREFIX_NAME=nico-local-dpf-host-network \
  NICO_LOCAL_SITE_IP_BLOCK_NAME=nico-local-dpf-site-network \
  NICO_LOCAL_ALLOCATION_NAME=nico-local-dpf-network-allocation \
  "$repo_root/library/nico/lab/build/configure-vpc.sh"
