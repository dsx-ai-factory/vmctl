#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

# DPF emits this placeholder when a service template contains a port for which
# the enrolled single-port lab DPU has no matching network attachment. It is
# not a usable CNI network and must not reach the rendered service DaemonSet.
jq -ce 'map(select(
  (.name == "invalid-network" and .namespace == "invalid-namespace") | not
))'
