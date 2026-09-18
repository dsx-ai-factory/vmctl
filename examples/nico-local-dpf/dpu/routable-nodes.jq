# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Kubelet readiness alone can pass with every QEMU guest using 10.0.2.15.
(.items | length) == $count and
all(.items[];
  any(.status.conditions[]?; .type == "Ready" and .status == "True") and
  ([.status.addresses[]? | select(.type == "InternalIP") | .address] |
    length == 1 and all(.[]; test("^192\\.168\\.50\\.[0-9]+$")))) and
([.items[].status.addresses[]? | select(.type == "InternalIP") | .address] |
  unique | length == $count)
