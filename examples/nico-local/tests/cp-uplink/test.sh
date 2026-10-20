#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
test_dir=$(cd -- "$(dirname -- "$0")" && pwd)
python3 "$test_dir/test.py"

python3 "$test_dir/test-routing.py"

python3 "$test_dir/test-bgp.py"

python3 "$test_dir/test-admin-gateway.py"

python3 "$test_dir/test-oob.py"
