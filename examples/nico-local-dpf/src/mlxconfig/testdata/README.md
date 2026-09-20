<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

`check_dpu_mode.sh` is the unmodified DPF v26.4.0 node-problem-detector check:
https://github.com/NVIDIA/doca-platform/blob/v26.4.0/deploy/charts/dpu-networking/charts/node-problem-detector/scripts/check_dpu_mode.sh

The test replaces only the namespace-entry boundary and runs the real shim
query and upstream parser. It models an unexpanded MST glob; it does not claim
to reproduce privileged-container device visibility or Kubernetes itself.
