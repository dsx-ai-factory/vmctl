#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

# DPF emits the placeholder when the service template requests a port that the
# enrolled single-port lab DPU does not advertise. The stock HBN values also
# include the second physical port and its host PF even though this hardware
# model exposes only p0. None of those entries is a real lab attachment.
jq -ce 'map(select(
  ((.name == "invalid-network" and .namespace == "invalid-namespace") or
   .interface == "p1_if" or .interface == "pf1hpf_if") | not
))'
