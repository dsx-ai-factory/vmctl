# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
(["p0_if", "p1_if", "pf0hpf_if"] + [range(0;14) | "pf0vf\(.)_if"] | sort) as $nico_interfaces |
(["p0_if", "p1_if", "pf0vf3_if", "pf1vf3_if"] | sort) as $upstream_interfaces |
[.items[] | select(.metadata.deletionTimestamp == null) |
  ([.spec.template.spec.containers[] | select(.name == "doca-hbn") |
    .resources.requests["nvidia.com/bf_sf"] | tonumber] | first) as $sfs |
  (.spec.template.metadata.annotations["k8s.v1.cni.cncf.io/networks"] |
    fromjson | map(select((.name != "invalid-network" or
      .namespace != "invalid-namespace" or .interface != "invalid-interface") and
      (.name != "iprequest" or
        (.interface != "ip_lo" and .interface != "ip_pf0vf3" and .interface != "ip_pf1vf3")))) |
    map(.interface) | sort) as $interfaces |
  select(($sfs == 17 and $interfaces == $nico_interfaces) or
    ($sfs == 4 and $interfaces == $upstream_interfaces))] |
sort_by(.metadata.creationTimestamp) | last // empty
