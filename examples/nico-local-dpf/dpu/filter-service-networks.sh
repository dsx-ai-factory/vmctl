#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

# Retained for callers of this old helper. DPF deliberately inserts its
# invalid-network gate until pod-IPAM has supplied MTU/IPAM CNI arguments.
# Only that controller may remove the gate; pass the annotation unchanged.
jq -ce '.'
