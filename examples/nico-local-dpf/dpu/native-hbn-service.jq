# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Agent configuration is node-specific. A cluster-wide load-balanced NVUE
# Service would send a DPU's configuration to the wrong HBN instance.
.spec.internalTrafficPolicy == "Local" and
.spec.selector["app.kubernetes.io/name"] == "hbn" and
any(.spec.ports[]; .port == 8765 and .targetPort == 8765 and .protocol == "TCP")
