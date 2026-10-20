#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ $# -ge 2 ]] || { echo 'usage: build-image.sh TAG BUILD_DIRECTORY [VM_BUILD_ARGUMENTS...]' >&2; exit 2; }
example=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
tag=$1
recipe=$(realpath "$2")
shift 2
# Source and imported artifacts participate in vm's normal context cache key.
export PKR_VAR_netris_management_dns="$example/configure-management-dns.py"
python3 "$example/../nico-local/stage-build-inputs.py" "$recipe"
vm image build -t "$tag" "$@" "$recipe"
