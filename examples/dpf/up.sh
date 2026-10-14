#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example=$(cd -- "$(dirname -- "$0")" && pwd)
"$example/scripts/check-host.sh"
: "${BMC_MOCK_IMAGE:?Set the published patched BMC image reference; see README.md}"
vm stack -f "$example/vm.yaml" validate
vm stack -f "$example/vm.yaml" up
