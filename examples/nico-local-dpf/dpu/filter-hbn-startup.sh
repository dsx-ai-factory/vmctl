#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

# Keep the upstream HBN configuration intact except for interfaces backed by
# the second physical port, which the single-port lab DPU does not expose.
sed '/^      p1_if:$/,+1d; /^      pf1hpf_if:$/,+1d'
