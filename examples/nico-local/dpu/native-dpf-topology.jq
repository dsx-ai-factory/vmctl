# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Validate NICo's render without changing its inventory or generated workloads.
def host_interfaces: ["c0pf0"] + [range(0;14) | "c0pf0vf\(.)"];
def hbn_interfaces: ["p0_if", "p1_if", "pf0hpf_if"] + [range(0;14) | "pf0vf\(.)_if"];
if .kind == "DPUServiceConfiguration" and .spec.deploymentServiceName == "doca-hbn" then
  if (.spec.interfaces | map(.name) | sort) == (hbn_interfaces | sort) and
     ((.spec.serviceConfiguration.helmChart.values.resources["nvidia.com/bf_sf"] // 17 | tonumber) == 17)
  then . else error("expected native HBN inventory: two uplinks, one PF and fourteen VFs") end
elif .kind == "DPUServiceTemplate" and .spec.deploymentServiceName == "doca-hbn" then
  if (.spec.helmChart.values.resources["nvidia.com/bf_sf"] | tonumber) == 17
  then . else error("expected native HBN template to request seventeen SFs") end
elif .kind == "DPUDeployment" and .spec.services["doca-hbn"] != null then
  if ([.spec.serviceChains.switches[].ports[] | .serviceInterface.matchLabels.interface // empty] | sort)
       == ((["p0", "p1"] + host_interfaces) | sort) and
     ([.spec.serviceChains.switches[].ports[] | select(.service.name == "doca-hbn") | .service.interface] | sort)
       == (hbn_interfaces | sort)
  then . else error("expected NICo's typed intercept service chains with both uplinks") end
else error("expected the native HBN template, configuration or its DPUDeployment") end
