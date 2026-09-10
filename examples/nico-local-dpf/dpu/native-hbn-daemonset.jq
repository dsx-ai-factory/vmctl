# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
(["p0_if", "p1_if", "pf0hpf_if"] + [range(0;14) | "pf0vf\(.)_if"] | sort) as $interfaces |
[.items[] | select(.metadata.deletionTimestamp == null) |
  select(any(.spec.template.spec.containers[]; .name == "doca-hbn" and
    (.resources.requests["nvidia.com/bf_sf"] | tonumber) == 17)) |
  select(.spec.template.metadata.annotations["k8s.v1.cni.cncf.io/networks"] |
    fromjson | map(select(.name != "invalid-network" or
      .namespace != "invalid-namespace" or .interface != "invalid-interface")) |
    map(.interface) | sort == $interfaces)] |
sort_by(.metadata.creationTimestamp) | last // empty
