#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

export VM_LIBRARY_TEST_POWER_OPERATION_QUERY=1
# shellcheck source=../redfish-power/test.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/../redfish-power/test.sh"
