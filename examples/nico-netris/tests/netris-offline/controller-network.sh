#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
# Network and Kubernetes identity belong to the image's boot services.
# Never restart an in-progress controller installation from the test runner.
systemctl is-active --quiet netris-network.service
ip -4 address show dev enp1s0 | grep -F '192.168.50.2/24'
