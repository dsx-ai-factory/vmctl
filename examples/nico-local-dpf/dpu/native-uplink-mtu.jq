# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Emit a narrow, optimistic-concurrency JSON patch for the owning deployment.
# DPF injects each switch's serviceMTU into CNI args, overriding the NAD MTU.
# Its 1500 default truncates VXLAN on a system/veth representor even after
# native HBN raises the in-pod endpoint. Leave all host-facing chains unchanged.
if .kind != "DPUDeployment" or (.metadata.resourceVersion | type) != "string"
then error("expected a versioned DPUDeployment") else . end |
. as $owner |
[.spec.serviceChains.switches | to_entries[] |
  select(any(.value.ports[]; .service.name == "doca-hbn" and
    (.service.interface == "p0_if" or .service.interface == "p1_if")))] as $uplinks |
if ($uplinks | length) != 2 or
   ([$uplinks[].value.ports[] | select(.service.name == "doca-hbn") | .service.interface] | sort) != ["p0_if","p1_if"] or
   any($uplinks[];
     .value as $switch |
     [$switch.ports[] | .serviceInterface.matchLabels.interface // empty] as $physical |
     [$switch.ports[] | select(.service.name == "doca-hbn") | .service.interface] as $service |
     ($physical | length) != 1 or $service != [($physical[0] + "_if")])
then error("expected exactly one native HBN chain for each physical uplink") else . end |
[$uplinks[] | select(.value.serviceMTU != 9000) |
  {op:"add",path:("/spec/serviceChains/switches/\(.key)/serviceMTU"),value:9000}] |
if length == 0 then [] else
  [{op:"test",path:"/metadata/resourceVersion",value:$owner.metadata.resourceVersion}] + .
end
