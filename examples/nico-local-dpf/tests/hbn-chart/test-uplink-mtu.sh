#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
PYTHONDONTWRITEBYTECODE=1 python3 "$(dirname -- "$0")/test-native-uplink-mtu.py"
