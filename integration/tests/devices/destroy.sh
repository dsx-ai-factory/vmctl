#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
# shellcheck source=common.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/common.sh"

status=0
vm_for "$LOCAL_STATE" stack down --force --remove-orphans -f "$TEST_DIR/vm.yaml" || status=$?
vm_for "$LEFT_STATE" stack down --force --remove-orphans -f "$TEST_DIR/left.yaml" || status=$?
vm_for "$RIGHT_STATE" stack down --force --remove-orphans -f "$TEST_DIR/right.yaml" || status=$?
exit "$status"
